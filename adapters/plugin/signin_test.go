package plugin

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func signInEntry(edit func(map[string]any)) map[string]any {
	m := map[string]any{"id": "ex", "title": "Sign in to Example", "authorization_endpoint": "https://accounts.example.net/auth?audience=api",
		"token_endpoint": "https://api.example.com/token", "client_id": "abc", "scopes": []any{"read", "write"}, "sent_to": []any{"https://api.example.com"}}
	if edit != nil {
		edit(m)
	}
	return m
}

func TestManifestSignIn(t *testing.T) {
	read := func(list any) (*Manifest, error) {
		return ParseManifest(manifest(func(m map[string]any) { m["batiyao_plugin"], m["sign_in"] = "1.2", list }), "")
	}
	m, err := read([]any{signInEntry(nil), signInEntry(func(m map[string]any) {
		m["id"], m["scopes"], m["sent_to"] = "two", nil, []any{"wss://live.example.com", "https://api.example.com", "https://API.example.com:443"}
	})})
	if err != nil {
		t.Fatal(err)
	}
	if s := m.SignIn("two"); s == nil || len(s.Scopes) != 0 || strings.Join(s.SentTo, " ") != "wss://live.example.com https://api.example.com" || s.Site() != "accounts.example.net" {
		t.Errorf("%+v", s)
	}
	set := func(k string, v any) []any {
		return []any{signInEntry(func(m map[string]any) { m[k] = v })}
	}
	for want, list := range map[string]any{
		"sign_in: ":                       map[string]any{},
		"id is 2 to 20":                   set("id", "Ex"),
		"is used twice":                   []any{signInEntry(nil), signInEntry(nil)},
		"needs a title of at most 40":     set("title", " "),
		"ex needs a title":                set("title", strings.Repeat("x", 41)),
		"authorization_endpoint is an":    set("authorization_endpoint", "http://accounts.example.net/auth"),
		"ex: authorization_endpoint is":   set("authorization_endpoint", "https://192.168.1.1/auth"),
		": authorization_endpoint is":     set("authorization_endpoint", "https://me@accounts.example.net/auth"),
		"token_endpoint is an":            set("token_endpoint", "https://other.example.com/token"),
		"ex: token_endpoint is":           set("token_endpoint", "https://api.example.com/token#x"),
		"needs a client_id":               set("client_id", " "),
		"scopes is a list of words":       set("scopes", []any{"a b"}),
		"needs sent_to: at least one":     set("sent_to", nil),
		`sent_to "https://o.example.com"`: set("sent_to", []any{"https://o.example.com"}),
	} {
		if _, err := read(list); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
	}
	// Tokens are for what they were given for.
	a := *m.SignIn("ex")
	b := a
	b.Scopes = []string{"write", "read"}
	if a.file() != b.file() {
		t.Error("the order of scopes matters")
	}
	b.SentTo = append(b.SentTo, "https://b.com")
	if a.file() == b.file() {
		t.Error("tokens outlive a changed sign-in")
	}
}

// tokenSite is a service that signs people in, at example.com.
type tokenSite struct {
	mu     sync.Mutex
	answer string // to /token
	status int
}

func (s *tokenSite) set(status int, answer string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status, s.answer = status, answer
}

func signInSite(t *testing.T) (*tokenSite, *site) {
	s := &tokenSite{status: 200}
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	web := internet(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			s.mu.Lock()
			defer s.mu.Unlock()
			w.WriteHeader(s.status)
			fmt.Fprint(w, s.answer)
		case "/to":
			w.Header().Set("Location", r.URL.Query().Get("u"))
			w.WriteHeader(307)
		case "/live":
			if c, err := up.Upgrade(w, r, nil); err == nil {
				_ = c.WriteMessage(websocket.TextMessage, []byte(r.Header.Get("Authorization")[:7]))
				_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1000, ""), time.Now().Add(time.Second))
				c.Close()
			}
		default:
			w.Header().Set("X-Echo", r.Header.Get("Authorization"))
			fmt.Fprint(w, len(r.Header.Get("Authorization")), r.URL.Query().Get("t") != "")
		}
	})
	return s, web
}

const signInCode = `
const { signIn, signedIn, signOut } = batiyao.plugin;
if (args.op === 'in') return await signIn(args.id);
if (args.op === 'status') return await signedIn(args.id);
if (args.op === 'out') { await signOut(args.id); return 'out'; }
if (args.op === 'live') {
  const got = [];
  const w = new WebSocket('wss://example.com/live', [], { headers: { Authorization: 'Bearer {{sign_in:' + args.id + '}}' } });
  w.onmessage = (e) => got.push(e.data);
  return await new Promise((r) => { w.onclose = (e) => r([...got, e.code, e.reason].join('|')); });
}
const r = await fetch(args.url, { headers: args.headers });
const text = await r.text();
return [r.status, r.url, r.headers.get('x-echo'), args.tell ? text + args.tell : text].join(' ');`

func signInPlugin(home string) Running {
	p := webPlugin(serving(signInCode))
	p.Manifest.SignIns = []SignIn{{ID: "ex", Title: "Sign in to Example", Page: "https://accounts.example.net/auth?audience=api&scope=x", Token: "https://example.com/token", ClientID: "abc", Scopes: []string{"read", "write"}, SentTo: []string{"https://example.com", "wss://example.com"}}}
	p.SignIns = signInFolder(home, p.Manifest.Name)
	p.Activity = filepath.Join(Folder(home, p.Manifest.Name), activityFile)
	if err := os.MkdirAll(Folder(home, p.Manifest.Name), 0o700); err != nil {
		panic(err)
	}
	return p
}

// keeping keeps what a sign-in gave, for a plugin that is there.
func keeping(home, name string) func(Signed) error {
	return func(s Signed) error { return KeepSigned(home, name, s, func() bool { return true }) }
}

// come is the person's browser coming back, through Batiyao's page.
func come(t *testing.T, f *SignInFlow, q url.Values) (int, string) {
	t.Helper()
	u, _ := url.Parse(f.URL)
	port := strings.Split(u.Query().Get("state"), ".")[1]
	resp, err := http.Get("http://127.0.0.1:" + port + returnPath + "?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func notes(home, name string) string {
	var out []string
	for _, a := range LoadActivity(home, name) {
		if a.Kind == "sign-in" {
			out = append([]string{a.Host + " " + a.Note}, out...)
		}
	}
	return strings.Join(out, "\n")
}

func TestSignIn(t *testing.T) {
	s, web := signInSite(t)
	home := t.TempDir()
	p := signInPlugin(home)
	name := p.Manifest.Name
	r := running(t, p)
	do := func(a map[string]any) string { t.Helper(); return words(r.tool(t, a)) }
	type m = map[string]any
	bearer := m{"Authorization": "Bearer {{sign_in:ex}}"}

	// Before: nothing goes, and nobody is there to ask.
	for _, c := range []struct {
		a    m
		want string
	}{
		{m{"op": "status", "id": "ex"}, "false"},
		{m{"op": "in", "id": "ex"}, "false"},
		{m{"op": "in", "id": "no"}, `! Error: no sign-in "no" in the manifest`},
		{m{"op": "status", "id": ""}, "! TypeError: A sign-in id is needed."},
		{m{"url": "https://example.com/", "headers": bearer}, "! TypeError: not signed in: ex"},
		{m{"url": "https://example.com/", "headers": m{"X": "{{sign_in:no}}"}}, `! TypeError: No sign-in "no" in the manifest.`},
		{m{"op": "live", "id": "ex"}, "1006|not signed in: ex"},
	} {
		if got := do(c.a); got != c.want {
			t.Errorf("%v: %s, want %s", c.a, got, c.want)
		}
	}
	if web.count() != 0 {
		t.Error("a request went out")
	}

	// The page asks for all it should, and for a code only this attempt can use.
	s.set(200, `{"access_token":"tok/en+1 one","token_type":"Bearer","expires_in":30,"refresh_token":"r1"}`)
	f, err := BeginSignIn(home, p.Manifest, "ex", keeping(home, p.Manifest.Name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	u, _ := url.Parse(f.URL)
	q := u.Query()
	if u.Host != "accounts.example.net" || u.Path != "/auth" || q.Get("audience") != "api" || q.Get("response_type") != "code" || q.Get("client_id") != "abc" || q.Get("redirect_uri") != ReturnAddress ||
		q.Get("scope") != "read write" || q.Get("code_challenge_method") != "S256" || !strings.HasPrefix(q.Get("state"), "pc1.") || len(strings.Split(q.Get("state"), ".")[2]) != 43 {
		t.Errorf("%s", f.URL)
	}
	// Another page's guess doesn't end it.
	if code, page := come(t, f, url.Values{"code": {"c"}, "state": {"pc1.1.x"}}); code != 400 || !strings.Contains(page, "the answer to this sign-in") {
		t.Errorf("%d %s", code, page)
	}
	if err := f.Paste(context.Background(), "https://evil.net/oauth/mcp/callback?"+url.Values{"code": {"c"}, "state": {q.Get("state")}}.Encode()); !errors.Is(err, errNotMine) {
		t.Error(err)
	}
	if code, page := come(t, f, url.Values{"code": {"the code"}, "state": {q.Get("state")}, "iss": {"x"}}); code != 200 || !strings.Contains(page, "signed in to accounts.example.net for") || strings.Contains(page, "the code") {
		t.Errorf("%d %s", code, page)
	}
	if err := f.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, body := web.last()
	form, _ := url.ParseQuery(string(body))
	sum := sha256.Sum256([]byte(form.Get("code_verifier")))
	if form.Get("grant_type") != "authorization_code" || form.Get("code") != "the code" || form.Get("redirect_uri") != ReturnAddress || form.Get("client_id") != "abc" || base64.RawURLEncoding.EncodeToString(sum[:]) != q.Get("code_challenge") {
		t.Errorf("%v", form)
	}
	if !SignedIn(home, name, p.Manifest.SignIns[0]) || do(m{"op": "status", "id": "ex"}) != "true" || do(m{"op": "in", "id": "ex"}) != "true" {
		t.Error("not signed in")
	}
	_ = filepath.Walk(p.SignIns, func(f string, fi os.FileInfo, err error) error {
		if err != nil || runtime.GOOS != "windows" && !fi.IsDir() && fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v", f, err)
		}
		return nil
	})

	// The token is about to run out: a new one is asked for, once.
	s.set(200, `{"access_token":"second/token+2","token_type":"bearer","expires_in":3600,"refresh_token":"r2"}`)
	before := web.count()
	if got := do(m{"url": "https://example.com/a?t={{sign_in:ex}}", "headers": bearer}); got != "200 https://example.com/a?t={{sign_in:ex}} Bearer {{sign_in:ex}} 21 true" {
		t.Error(got)
	}
	if req, _ := web.last(); req.Header.Get("Authorization") != "Bearer second/token+2" || req.URL.Query().Get("t") != "second/token+2" {
		t.Errorf("%v %v", req.URL, req.Header)
	}
	do(m{"url": "https://example.com/a", "headers": bearer})
	if web.count() != before+3 {
		t.Errorf("%d requests", web.count()-before)
	}
	if got := do(m{"op": "live", "id": "ex"}); got != "Bearer |1000|" {
		t.Error(got)
	}

	// Only where its sent_to says, however it is written.
	before = web.count()
	for u, h := range map[string]any{"https://b.example.com/": bearer, "https://b.example.com/%7B%7Bsign_in%3Aex%7D%7D": m{}, "https://b.example.com/?a={{SIGN_IN:ex}}": m{}} {
		if got := do(m{"url": u, "headers": h}); got != `! TypeError: Sign-in "ex" may not be sent to b.example.com.` {
			t.Errorf("%s: %s", u, got)
		}
	}
	if web.count() != before {
		t.Error("a request went out")
	}
	if got := do(m{"url": "https://example.com/to?u=https://b.example.com/", "headers": bearer}); got != `! TypeError: Sign-in "ex" may not be sent to b.example.com.` || web.count() != before+1 {
		t.Error("redirected:", got)
	}
	if got := do(m{"url": "https://example.com/", "headers": bearer, "tell": " second/token+2"}); !strings.Contains(got, "held one of its owner's settings") {
		t.Error("told:", got)
	}

	// Signed out, by the plugin.
	if do(m{"op": "out", "id": "ex"}) != "out" || do(m{"op": "status", "id": "ex"}) != "false" {
		t.Error("still signed in")
	}
	want := "https://accounts.example.net it asked you to sign in\nhttps://accounts.example.net signed in\nhttps://example.com refreshed\nhttps://accounts.example.net signed out"
	if got := notes(home, name); got != want {
		t.Errorf("the list:\n%s\nwant\n%s", got, want)
	}
	all, _ := json.Marshal(LoadActivity(home, name))
	for _, no := range []string{"second/token", "tok/en", "the code", "r2"} {
		if strings.Contains(string(all), no) {
			t.Errorf("the list holds %q", no)
		}
	}
	for _, want := range []string{`"refused":"not signed in: ex"`, `"refused":"sign-in \"ex\" may not be sent to b.example.com"`, `"note":"sign-in used: ex"`, `"kind":"websocket","host":"wss://example.com"`} {
		if !strings.Contains(string(all), want) {
			t.Errorf("the list has no %s: %s", want, all)
		}
	}
}

// What goes wrong when tokens are renewed.
func TestSignInRefresh(t *testing.T) {
	s, web := signInSite(t)
	home := t.TempDir()
	p := signInPlugin(home)
	in := p.Manifest.SignIns[0]
	r := running(t, p)
	k := &tokenStore{dir: p.SignIns}
	past := time.Now().Add(-time.Hour)
	get := func() string {
		return words(r.tool(t, map[string]any{"url": "https://example.com/", "headers": map[string]any{"Authorization": "Bearer {{sign_in:ex}}"}}))
	}
	keep := func(tk tokens) {
		if err := k.write(in, &tk); err != nil {
			t.Fatal(err)
		}
	}
	// The service is down: kept for next time.
	keep(tokens{Access: "old-token", Refresh: "r1", Expires: &past})
	s.set(503, "busy")
	if got := get(); got != "! TypeError: not signed in: ex" || k.read(in) == nil {
		t.Error(got)
	}
	// One that sends no new refresh token keeps the old one.
	s.set(200, `{"access_token":"new-token","token_type":"bearer"}`)
	if got := get(); !strings.HasPrefix(got, "200 ") || k.read(in).Refresh != "r1" || k.read(in).Expires != nil {
		t.Error(got, k.read(in))
	}
	// The service won't: signing in again is the way.
	keep(tokens{Access: "old-token", Refresh: "r1", Expires: &past})
	s.set(400, `{"error":"invalid_grant"}`)
	if got := get(); got != "! TypeError: not signed in: ex" || k.read(in) != nil {
		t.Error(got)
	}
	keep(tokens{Access: "old-token", Expires: &past})
	n := web.count()
	if got := get(); got != "! TypeError: not signed in: ex" || k.read(in) != nil || web.count() != n {
		t.Error(got)
	}
	r.web.list.save()
	want := "https://example.com refresh failed: example.com didn't answer properly\nhttps://example.com refreshed\nhttps://example.com refresh refused: sign in again\nhttps://example.com refresh refused: sign in again"
	if got := notes(home, p.Manifest.Name); got != want {
		t.Errorf("the list:\n%s\nwant\n%s", got, want)
	}
	// Six at once ask for one new token.
	keep(tokens{Access: "old-token", Refresh: "r1", Expires: &past})
	s.set(200, `{"access_token":"new-token","token_type":"bearer","expires_in":3600}`)
	n = web.count()
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := r.web.signIns.token(context.Background(), in); got != "new-token" {
				t.Error(got)
			}
		}()
	}
	wg.Wait()
	if web.count() != n+1 {
		t.Errorf("%d requests", web.count()-n)
	}
	// A version with another sign-in starts without.
	m := *p.Manifest
	m.SignIns = nil
	KeepSignIns(home, &m)
	if SignedIn(home, m.Name, in) {
		t.Error("kept for a version without it")
	}
}

func TestSignInEnds(t *testing.T) {
	s, _ := signInSite(t)
	home := t.TempDir()
	p := signInPlugin(home)
	begin := func() *SignInFlow {
		f, err := BeginSignIn(home, p.Manifest, "ex", keeping(home, p.Manifest.Name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(f.Close)
		return f
	}
	for _, c := range []struct {
		q      url.Values
		status int
		answer string
		want   string
	}{
		{url.Values{"error": {"access_denied"}}, 200, "", "you chose not to allow it"},
		{url.Values{"error": {"server_error<b>"}}, 200, "", "accounts.example.net didn't sign you in (server_error<b>)"},
		{url.Values{}, 200, "", "it didn't finish"},
		{url.Values{"code": {"c"}}, 200, `{"access_token":"x","token_type":"mac"}`, "gave a kind of token"},
		{url.Values{"code": {"c"}}, 400, `{"error":"invalid_grant"}`, "the service said no (invalid_grant)"},
		{url.Values{"code": {"c"}}, 200, `<html>`, "example.com didn't answer properly"},
	} {
		s.set(c.status, c.answer)
		f := begin()
		c.q.Set("state", f.state)
		code, page := come(t, f, c.q)
		if err := f.Wait(context.Background()); err == nil || !strings.Contains(err.Error(), c.want) || code != 400 || strings.Contains(page, "<b>") {
			t.Errorf("%v: %d %v", c.q, code, err)
		}
	}
	if SignedIn(home, p.Manifest.Name, p.Manifest.SignIns[0]) {
		t.Error("signed in")
	}
	// From another computer, the address of the page it ended on.
	s.set(200, `{"access_token":"x-token"}`)
	f := begin()
	if err := f.Paste(context.Background(), " "+ReturnAddress+"?"+url.Values{"code": {"c"}, "state": {f.state}}.Encode()+"\n"); err != nil || f.Wait(context.Background()) != nil {
		t.Error(err)
	}
	if !SignedIn(home, p.Manifest.Name, p.Manifest.SignIns[0]) {
		t.Error("not signed in")
	}
	// Nobody comes.
	was := SignInTime
	SignInTime = 20 * time.Millisecond
	defer func() { SignInTime = was }()
	if err := begin().Wait(context.Background()); err == nil || !strings.Contains(err.Error(), "nobody signed in") {
		t.Error(err)
	}
}
