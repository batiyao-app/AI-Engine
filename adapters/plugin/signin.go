package plugin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Signing in to a service (plugin spec 1.2). The person does it on the
// service's own page in their own browser, and the engine keeps the tokens:
// the plugin writes {{sign_in:<id>}} where one goes, and web (net.go) puts
// it in, only for the sites in that sign-in's sent_to. It is OAuth's
// authorization code with PKCE and state, for a public client, as on phones.

// SignIn is one service a plugin can have the person sign in to.
type SignIn struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Page     string   `json:"-"` // the authorization endpoint
	Token    string   `json:"-"` // the token endpoint
	ClientID string   `json:"-"`
	Scopes   []string `json:"scopes"`
	SentTo   []string `json:"sent_to"`
}

// Site is where the person signs in, to show them.
func (s SignIn) Site() string { return hostOf(s.Page) }

// CompletedBy is the site that turns the sign-in into tokens, where it isn't
// Site: "" otherwise. Whoever has it could use the account, so the person
// is shown it.
func (s SignIn) CompletedBy() string {
	if h := hostOf(s.Token); h != s.Site() {
		return h
	}
	return ""
}

func hostOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func originOfAddress(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return address
	}
	return originOf(u)
}

// file is the name its tokens are kept under. It stands for all of what they
// were given for, so a version that changes any of it starts without.
func (s SignIn) file() string {
	scopes, to := slices.Clone(s.Scopes), slices.Clone(s.SentTo)
	sort.Strings(scopes)
	sort.Strings(to)
	b, _ := json.Marshal([]any{s.ID, s.Page, s.Token, s.ClientID, scopes, to})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:16])
}

// Same says whether tokens given for s are good for o.
func (s SignIn) Same(o SignIn) bool { return s.file() == o.file() }

var signInRe = regexp.MustCompile(`^[a-z0-9-]{2,20}$`)

// signInAddress is an address a sign-in may use: https, on the public
// internet, without a name or a fragment. "" when it isn't one.
func signInAddress(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Fragment != "" || u.User != nil || u.Opaque != "" || len(s) > 2000 || Origin(u.Scheme+"://"+u.Host, false) == "" {
		return ""
	}
	return u.String()
}

// readSignIns reads the manifest's sign_in.
func (m *Manifest) readSignIns(raw json.RawMessage) error {
	m.SignIns = []SignIn{}
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if !m.v("1.2") {
		return errors.New(`sign_in needs "batiyao_plugin": "1.2"`)
	}
	var list []struct {
		ID       string   `json:"id"`
		Title    string   `json:"title"`
		Page     string   `json:"authorization_endpoint"`
		Token    string   `json:"token_endpoint"`
		ClientID string   `json:"client_id"`
		Scopes   []string `json:"scopes"`
		SentTo   []string `json:"sent_to"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return fmt.Errorf("sign_in: %w", err)
	}
	for _, j := range list {
		s := SignIn{ID: j.ID, Title: line(j.Title), Page: signInAddress(j.Page), Token: signInAddress(j.Token), ClientID: strings.TrimSpace(j.ClientID), Scopes: []string{}, SentTo: []string{}}
		switch {
		case !signInRe.MatchString(s.ID):
			return errors.New("each sign_in id is 2 to 20 lowercase letters, digits and -")
		case m.SignIn(s.ID) != nil:
			return fmt.Errorf("the sign_in id %s is used twice", s.ID)
		case s.Title == "" || len([]rune(s.Title)) > 40:
			return fmt.Errorf("sign_in %s needs a title of at most 40 characters", s.ID)
		case s.Page == "":
			return fmt.Errorf("sign_in %s: authorization_endpoint is an https address on the public internet", s.ID)
		case batiyaos(originOfAddress(s.Page)):
			return fmt.Errorf("sign_in %s: authorization_endpoint can't be Batiyao's own", s.ID)
		case s.Token == "" || !m.allows(originOfAddress(s.Token)):
			return fmt.Errorf("sign_in %s: token_endpoint is an https address whose site is in allowed_hosts", s.ID)
		case s.ClientID == "":
			return fmt.Errorf("sign_in %s needs a client_id", s.ID)
		case len(j.SentTo) == 0:
			return fmt.Errorf("sign_in %s needs sent_to: at least one of allowed_hosts", s.ID)
		}
		for _, x := range j.Scopes {
			if x == "" || strings.ContainsFunc(x, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
				return fmt.Errorf("sign_in %s: scopes is a list of words", s.ID)
			}
			s.Scopes = append(s.Scopes, x)
		}
		for _, t := range j.SentTo {
			o := Origin(t, true)
			if o == "" || !m.allows(o) {
				return fmt.Errorf("sign_in %s is sent_to %q, which isn't in allowed_hosts", s.ID, t)
			}
			if !slices.Contains(s.SentTo, o) {
				s.SentTo = append(s.SentTo, o)
			}
		}
		m.SignIns = append(m.SignIns, s)
	}
	return nil
}

// SignIn is the one with this id, or nil.
func (m *Manifest) SignIn(id string) *SignIn {
	for i := range m.SignIns {
		if m.SignIns[i].ID == id {
			return &m.SignIns[i]
		}
	}
	return nil
}

// --- Tokens ------------------------------------------------------------------

type tokens struct {
	Access  string     `json:"access_token"`
	Refresh string     `json:"refresh_token,omitempty"`
	Expires *time.Time `json:"expires_at,omitempty"`
}

func (t *tokens) fresh() bool { return t.Expires == nil || time.Until(*t.Expires) > time.Minute }

func signInFolder(home, name string) string { return filepath.Join(Folder(home, name), "sign-ins") }

// tokenStore keeps tokens in a folder, for this computer's owner only.
type tokenStore struct {
	dir string
	mu  sync.Mutex
}

func (k *tokenStore) read(s SignIn) *tokens {
	b, err := os.ReadFile(filepath.Join(k.dir, s.file()))
	var t tokens
	if k.dir == "" || err != nil || json.Unmarshal(b, &t) != nil || t.Access == "" {
		return nil
	}
	return &t
}

func (k *tokenStore) write(s SignIn, t *tokens) error {
	if k.dir == "" {
		return errors.New("there is nowhere to keep it")
	}
	if err := makeFolder(k.dir); err != nil {
		return err
	}
	b, _ := json.Marshal(t)
	now := time.Now()
	_ = os.Chtimes(filepath.Dir(k.dir), now, now) // in use: Sweep leaves it
	return writeFile(filepath.Join(k.dir, s.file()), b)
}

// alone waits until no other process renews this sign-in: the person's own
// apps may run the plugin beside the engine, and a service takes an old
// token once.
func (k *tokenStore) alone(s SignIn) (free func()) {
	at := filepath.Join(k.dir, s.file()+".renewing")
	for end := time.Now().Add(2 * askTime); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		f, err := os.OpenFile(at, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.Close()
			return func() { _ = os.Remove(at) }
		}
		fi, err := os.Stat(at)
		if err != nil && !os.IsNotExist(err) || !isDir(k.dir) {
			break
		}
		if err == nil && time.Since(fi.ModTime()) > askTime+5*time.Second {
			_ = os.Remove(at) // whoever made it has ended
		}
	}
	return func() {}
}

func (k *tokenStore) drop(s SignIn) bool {
	return k.dir != "" && os.Remove(filepath.Join(k.dir, s.file())) == nil
}

// SignedIn says whether a plugin has tokens for a sign-in.
func SignedIn(home, name string, s SignIn) bool {
	return checkName(name) == nil && (&tokenStore{dir: signInFolder(home, name)}).read(s) != nil
}

// SignOut forgets them.
func SignOut(home, name string, s SignIn) {
	if checkName(name) == nil && (&tokenStore{dir: signInFolder(home, name)}).drop(s) {
		recordSignIn(home, name, s.Page, "signed out")
	}
}

// KeepSignIns forgets the tokens of sign-ins this manifest doesn't have, or
// has changed.
func KeepSignIns(home string, m *Manifest) {
	dir := signInFolder(home, m.Name)
	list, _ := os.ReadDir(dir)
	for _, f := range list {
		if !slices.ContainsFunc(m.SignIns, func(s SignIn) bool { return s.file() == f.Name() }) {
			_ = os.Remove(filepath.Join(dir, f.Name()))
		}
	}
	_ = os.Remove(dir) // when it is empty
}

// Signed is what a finished sign-in gave: tokens, to be kept.
type Signed struct {
	SignIn
	tokens *tokens
}

// KeepSigned keeps them for a plugin on this computer. here says whether
// the version there now still has this sign-in: the plugin may have been
// removed, or changed, while the person was at the service.
func KeepSigned(home, name string, s Signed, here func() bool) error {
	gone := errors.New("the plugin isn't here any more")
	if checkName(name) != nil || !here() {
		return gone
	}
	k := &tokenStore{dir: signInFolder(home, name)}
	if k.write(s.SignIn, s.tokens) != nil {
		return errors.New("this computer couldn't keep it")
	}
	// Whoever removes it says so first and deletes then: what was written
	// after that goes now.
	if !here() {
		k.drop(s.SignIn)
		_ = os.Remove(k.dir)
		return gone
	}
	return nil
}

// recordSignIn puts a line in the plugin's list of connections from outside
// its process.
func recordSignIn(home, name, address, note string) {
	if !isDir(Folder(home, name)) {
		return
	}
	l := newActivityLog(filepath.Join(Folder(home, name), signInActivityFile))
	l.note(l.add("sign-in", originOfAddress(address)), note)
	l.save()
}

var errSignInRefused = errors.New("the service said no")

const askTime = 30 * time.Second

// askTokens asks a service's token endpoint. errSignInRefused is the service
// saying that the person has to sign in again.
func askTokens(ctx context.Context, s SignIn, form url.Values) (*tokens, error) {
	form.Set("client_id", s.ClientID)
	ctx, cancel := context.WithTimeout(ctx, askTime)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", s.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header["User-Agent"] = []string{""}
	tr := &http.Transport{DialContext: dial, TLSClientConfig: tlsConfig(), TLSHandshakeTimeout: 15 * time.Second, DisableKeepAlives: true}
	resp, err := (&http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return nil, errors.New("couldn't reach " + hostOf(s.Token))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var a struct {
		Access  string          `json:"access_token"`
		Type    string          `json:"token_type"`
		Refresh string          `json:"refresh_token"`
		In      json.RawMessage `json:"expires_in"` // seconds: some write them as a string
		Error   string          `json:"error"`      // some send it with a 200
	}
	bad := json.Unmarshal(b, &a) != nil
	switch {
	case slices.Contains([]string{"invalid_grant", "invalid_client", "unauthorized_client", "bad_refresh_token"}, a.Error):
		return nil, fmt.Errorf("%w (%s)", errSignInRefused, a.Error)
	case a.Error != "":
		return nil, fmt.Errorf("%s refused (%s)", hostOf(s.Token), line(clip(a.Error, 60)))
	case resp.StatusCode != 200 || bad:
		return nil, errors.New(hostOf(s.Token) + " didn't answer properly")
	case a.Access == "" || a.Type != "" && !strings.EqualFold(a.Type, "bearer"):
		return nil, errors.New(hostOf(s.Token) + " gave a kind of token the engine can't use")
	}
	t := &tokens{Access: a.Access, Refresh: a.Refresh}
	if in, err := strconv.ParseFloat(strings.Trim(string(a.In), `"`), 64); err == nil && in > 0 && in < 1e10 {
		at := time.Now().Add(time.Duration(in) * time.Second).UTC()
		t.Expires = &at
	}
	return t, nil
}

// signIns are a running plugin's.
type signIns struct {
	m     *Manifest
	store tokenStore
	list  *activityLog

	mu    sync.Mutex
	one   map[string]*sync.Mutex // one refresh at a time: a new token ends the old
	known map[string]string      // the tokens there have been, and whose they are
}

func newSignIns(m *Manifest, dir string, list *activityLog) *signIns {
	x := &signIns{m: m, store: tokenStore{dir: dir}, list: list, one: map[string]*sync.Mutex{}, known: map[string]string{}}
	// Known before any is used: a site may give back what a run before this
	// one left with it.
	for _, s := range m.SignIns {
		x.one[s.ID] = &sync.Mutex{}
		if t := x.store.read(s); t != nil {
			x.known[t.Access] = s.ID
		}
	}
	return x
}

func (x *signIns) record(address, note string) {
	x.list.note(x.list.add("sign-in", originOfAddress(address)), note)
}

// token is the current one for a request now, refreshed when it is about to
// run out; "" when there is none that works.
func (x *signIns) token(ctx context.Context, s SignIn) string {
	one := x.one[s.ID]
	one.Lock()
	defer one.Unlock()
	t := x.store.read(s)
	if t == nil {
		return ""
	}
	if !t.fresh() {
		free := x.store.alone(s)
		defer free()
		if t = x.store.read(s); t != nil && !t.fresh() {
			t = x.refresh(context.WithoutCancel(ctx), s, t)
		}
		if t == nil {
			return ""
		}
	}
	x.mu.Lock()
	x.known[t.Access] = s.ID
	x.mu.Unlock()
	return t.Access
}

func (x *signIns) refresh(ctx context.Context, s SignIn, old *tokens) *tokens {
	var t *tokens
	err := errSignInRefused
	if old.Refresh != "" {
		t, err = askTokens(ctx, s, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {old.Refresh}})
	}
	// The person may have signed in again, or out, meanwhile.
	if now := x.store.read(s); now == nil {
		return nil
	} else if now.Access != old.Access {
		return now
	}
	switch {
	case errors.Is(err, errSignInRefused):
		x.store.drop(s)
		x.record(s.Token, "refresh refused: sign in again")
		return nil
	case err != nil:
		x.record(s.Token, "refresh failed: "+err.Error()) // kept for next time
		return nil
	}
	if t.Refresh == "" {
		t.Refresh = old.Refresh
	}
	if x.store.write(s, t) != nil {
		x.record(s.Token, "refresh failed: this computer couldn't keep it")
		return nil
	}
	x.record(s.Token, "refreshed")
	return t
}

// do is batiyao.plugin.signIn, signedIn and signOut. Nobody is there to ask
// while a request runs, so signIn only says whether they are signed in; the
// plugin's page is where they do it again.
func (x *signIns) do(op, id string) (any, error) {
	s := x.m.SignIn(id)
	if s == nil {
		return nil, plain(`no sign-in "` + clip(id, 60) + `" in the manifest`)
	}
	switch op {
	case "in":
		if x.store.read(*s) != nil {
			return true, nil
		}
		x.record(s.Page, "it asked you to sign in")
		return false, nil
	case "status":
		return x.store.read(*s) != nil, nil
	case "out":
		if x.store.drop(*s) {
			x.record(s.Page, "signed out")
		}
	}
	return nil, nil
}

// signInMark is {{sign_in:<id>}}, as written or as addresses escape it.
var signInMark = regexp.MustCompile(`(?i)(?:\{\{|%7B%7B)sign_in(?::|%3A)([a-z0-9-]+)(?:\}\}|%7D%7D)`)

// exact is a refusal whose words plugins look for, given as they are.
type exact struct{ refused }

func (e exact) Unwrap() error { return e.refused }

// fill puts the current token wherever address and h have a mark, and gives
// the sign-ins it used.
func (x *signIns) fill(ctx context.Context, origin, address string, h http.Header) (string, []string, error) {
	if x == nil || !x.m.v("1.2") {
		return address, nil, nil
	}
	used := map[string]string{}
	all := []string{address}
	for _, v := range h {
		all = append(all, v...)
	}
	for _, text := range all {
		for _, f := range signInMark.FindAllStringSubmatch(text, -1) {
			id := f[1]
			s := x.m.SignIn(id)
			switch {
			case used[id] != "":
				continue
			case s == nil:
				return "", nil, refusef(`no sign-in "%s" in the manifest`, clip(id, 60))
			case !slices.Contains(s.SentTo, origin):
				return "", nil, refusef("sign-in %q may not be sent to %s", id, bare(origin))
			}
			if used[id] = x.token(ctx, *s); used[id] == "" {
				return "", nil, exact{refused("not signed in: " + id)}
			}
		}
	}
	if len(used) == 0 {
		return address, nil, nil
	}
	put := func(text string, escape func(string) string) string {
		return signInMark.ReplaceAllStringFunc(text, func(m string) string { return escape(used[signInMark.FindStringSubmatch(m)[1]]) })
	}
	for k, v := range h {
		h[k] = []string{put(v[0], func(s string) string { return s })}
		if strings.ContainsAny(h[k][0], "\r\n\x00") {
			return "", nil, refusef("the sign-in's token can't go in a header")
		}
	}
	out := put(address, percent)
	if u, err := url.Parse(out); err != nil || originOf(u) != origin {
		return "", nil, refusef("a sign-in can only go in the path or the query")
	}
	return out, slices.Sorted(maps.Keys(used)), nil
}

// percent is encodeURIComponent.
func percent(s string) string {
	s = url.QueryEscape(s)
	return strings.NewReplacer("+", "%20", "%21", "!", "%27", "'", "%28", "(", "%29", ")", "%2A", "*").Replace(s)
}

// secrets are the tokens there have been in this run, which the plugin's
// code never reads and no answer may hold.
func (x *signIns) secrets() (out []secret) {
	if x == nil {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	for t, id := range x.known {
		out = append(out, secret{key: id, token: true, value: t, sentTo: x.m.SignIn(id).SentTo})
	}
	return out
}

// --- Signing in ----------------------------------------------------------------

// ReturnAddress is where every service sends the person back to: Batiyao's
// page, which hands the answer to this engine at 127.0.0.1.
const ReturnAddress = "https://batiyao.com/oauth/mcp/callback"

const returnPath = "/oauth/mcp/callback"

// SignInTime is how long the person may take.
var SignInTime = 10 * time.Minute

// SignInFlow is one sign-in under way.
type SignInFlow struct {
	SignIn
	URL     string // the page to open
	Expires time.Time

	plugin          string
	keep            func(Signed) error
	record          func(address, note string)
	state, verifier string
	ln              net.Listener
	srv             *http.Server
	closed          atomic.Bool

	finishing sync.Mutex
	answered  bool // the service has answered, and result is what came of it
	result    error
	done      chan struct{} // closed when it is over
	err       error
}

func randomText(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// BeginSignIn starts one and waits for the person's browser to come back,
// on this computer only. End it with Close. keep gets what the service
// gives, unless the flow was closed before that came.
func BeginSignIn(home string, m *Manifest, id string, keep func(Signed) error) (*SignInFlow, error) {
	s := m.SignIn(id)
	if s == nil {
		return nil, fmt.Errorf("the plugin has no sign-in %q", clip(id, 60))
	}
	if err := checkName(m.Name); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("couldn't wait for the browser: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	f := &SignInFlow{SignIn: *s, plugin: m.DisplayName, keep: keep, ln: ln, done: make(chan struct{}), Expires: time.Now().Add(SignInTime).UTC(),
		record: func(address, note string) { recordSignIn(home, m.Name, address, note) },
		state:  fmt.Sprintf("pc1.%d.%s", port, randomText(32)), verifier: randomText(48)}
	challenge := sha256.Sum256([]byte(f.verifier))
	u, err := url.Parse(s.Page)
	if err != nil {
		ln.Close()
		return nil, err
	}
	q := u.Query()
	for k, v := range map[string]string{"response_type": "code", "client_id": s.ClientID, "redirect_uri": ReturnAddress, "state": f.state,
		"code_challenge": base64.RawURLEncoding.EncodeToString(challenge[:]), "code_challenge_method": "S256"} {
		q.Set(k, v)
	}
	if len(s.Scopes) > 0 {
		q.Set("scope", strings.Join(s.Scopes, " "))
	}
	u.RawQuery = q.Encode()
	f.URL = u.String()
	host := ln.Addr().String()
	f.srv = &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host || r.Method != "GET" || r.URL.Path != returnPath {
			http.NotFound(w, r)
			return
		}
		err := f.finish(r.Context(), r.URL.Query())
		f.page(w, err)
		if !errors.Is(err, errNotMine) {
			f.over(err)
		}
	})}
	go func() { _ = f.srv.Serve(ln) }()
	return f, nil
}

// errNotMine is an answer that isn't to this sign-in: it goes on waiting.
var errNotMine = errors.New("that isn't the answer to this sign-in")

// Paste finishes it with the address of the page the person's browser
// ended on, for a browser on another computer.
func (f *SignInFlow) Paste(ctx context.Context, address string) error {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Path != returnPath || !slices.Contains([]string{"batiyao.com", "www.batiyao.com", "127.0.0.1"}, u.Hostname()) {
		return errNotMine
	}
	if err = f.finish(ctx, u.Query()); !errors.Is(err, errNotMine) {
		f.over(err)
	}
	return err
}

func (f *SignInFlow) over(err error) {
	f.finishing.Lock()
	defer f.finishing.Unlock()
	select {
	case <-f.done:
	default:
		f.err = err
		close(f.done)
	}
}

// finish checks the answer and trades its code for tokens: once, for a code
// is good once, and a browser may ask for the page again.
func (f *SignInFlow) finish(ctx context.Context, q url.Values) error {
	f.finishing.Lock()
	defer f.finishing.Unlock()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(f.state)) != 1 {
		return errNotMine
	}
	if f.answered {
		return f.result
	}
	select {
	case <-f.done:
		return errNotMine
	default:
	}
	f.answered, f.result = true, f.trade(ctx, q)
	if f.result != nil {
		f.record(f.Page, "sign-in failed: "+f.result.Error())
	} else {
		f.record(f.Page, "signed in")
	}
	return f.result
}

func (f *SignInFlow) trade(ctx context.Context, q url.Values) error {
	switch e, code := q.Get("error"), q.Get("code"); {
	case e == "access_denied":
		return errors.New("you chose not to allow it")
	case e != "":
		return fmt.Errorf("%s didn't sign you in (%s)", f.Site(), line(clip(e, 60)))
	case code == "":
		return errors.New("it didn't finish")
	default:
		// The browser may leave as soon as it has asked.
		t, err := askTokens(context.WithoutCancel(ctx), f.SignIn, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {ReturnAddress}, "code_verifier": {f.verifier}})
		if err != nil {
			return err
		}
		if f.closed.Load() {
			return errors.New("it was stopped")
		}
		return f.keep(Signed{f.SignIn, t})
	}
}

// page is what the person's browser shows at the end.
func (f *SignInFlow) page(w http.ResponseWriter, err error) {
	title, words, code := "Signed in", "You're signed in to "+f.Site()+" for "+f.plugin+". You can close this page and go back.", 200
	if err != nil {
		title, words, code = "Not signed in", strings.ToUpper(err.Error()[:1])+err.Error()[1:]+". You can close this page and try again.", 400
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'sha256-"+hidesCodeHash+"'; frame-ancestors 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("Connection", "close")
	w.WriteHeader(code)
	fmt.Fprintf(w, `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>%s</title>
<style>body{font:17px/1.5 system-ui,sans-serif;max-width:32rem;margin:20vh auto 0;padding:0 1.5rem;color-scheme:light dark}h1{font-size:1.5rem}</style>
<h1>%s</h1><p>%s</p><script>%s</script></html>`, title, title, html.EscapeString(words), hidesCode)
}

// hidesCode takes the answer out of the address the browser shows and
// remembers.
const hidesCode = `history.replaceState(null,"","/")`

var hidesCodeHash = func() string {
	h := sha256.Sum256([]byte(hidesCode))
	return base64.StdEncoding.EncodeToString(h[:])
}()

// Wait is until the person is signed in, or it fails or takes too long.
func (f *SignInFlow) Wait(ctx context.Context) error {
	late := time.NewTimer(time.Until(f.Expires))
	defer late.Stop()
	select {
	case <-f.done:
		return f.err
	case <-ctx.Done():
		return ctx.Err()
	case <-late.C:
		return fmt.Errorf("nobody signed in within %d minutes", int(SignInTime.Minutes()))
	}
}

// ErrSkipped is the end of a sign-in the person went on without.
var ErrSkipped = errors.New("not signed in")

// Skip ends it without signing in.
func (f *SignInFlow) Skip() { f.over(ErrSkipped) }

// ErrNotThisSignIn is an address that isn't the end of this sign-in.
var ErrNotThisSignIn = errNotMine

// Close stops waiting. The page that says how it went still arrives.
func (f *SignInFlow) Close() {
	f.closed.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if f.srv.Shutdown(ctx) != nil {
		_ = f.srv.Close()
	}
}
