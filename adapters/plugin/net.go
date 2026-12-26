package plugin

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

// What one plugin may send and get, besides limits().
const (
	maxRedirects = 5
	maxWaiting   = 32 << 20 // on one socket, not sent yet
)

func socketIdle() time.Duration { return time.Duration(limits().SocketIdleSeconds) * time.Second }

// TestDial and TestRoots stand in for the internet in tests: a connection
// for a host and port, and who signed the test server's certificate. Both
// are nil in the engine.
var (
	TestDial  func(ctx context.Context, address string) (net.Conn, error)
	TestRoots *x509.CertPool
)

// refused is a request this package didn't let out, or cut short, with
// words for the plugin's author.
type refused string

func (r refused) Error() string { return string(r) }

func refusef(f string, a ...any) error { return refused(fmt.Sprintf(f, a...)) }

// said is why a request failed as the plugin reads it: a sentence, as on
// phones, but for the words of an exact one.
func said(err error) string {
	why := err.Error()
	var as exact
	switch {
	case errors.As(err, &as) || why == "":
		return why
	case strings.HasSuffix(why, " doesn't exist") || strings.HasSuffix(why, " points at a private or local address"):
		return why + "." // the host's name as it is
	}
	return strings.ToUpper(why[:1]) + why[1:] + "."
}

var refusedNets = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24",
		"192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/3",
		"2001::/23", "2001:db8::/32", "3fff::/20",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

var globalV6 = netip.MustParsePrefix("2000::/3")

// publicAddress says whether a is on the public internet: not this
// computer, its network, or an address that stands for one of those.
func publicAddress(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	if a.Is6() {
		b := a.As16()
		switch {
		case netip.MustParsePrefix("64:ff9b::/96").Contains(a): // NAT64
			return publicAddress(netip.AddrFrom4([4]byte(b[12:16])))
		case netip.MustParsePrefix("2002::/16").Contains(a): // 6to4
			return publicAddress(netip.AddrFrom4([4]byte(b[2:6])))
		case !globalV6.Contains(a):
			return false
		}
	}
	return a.IsValid() && !slices.ContainsFunc(refusedNets, func(p netip.Prefix) bool { return p.Contains(a) })
}

// nearby says whether a is this computer or on a network it is part of,
// which public addresses can be too (IPv6 at home, for one).
func nearby(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	list, _ := net.InterfaceAddrs()
	for _, i := range list {
		p, err := netip.ParsePrefix(i.String())
		if err == nil && p.Bits() >= 8 && p.Masked().Contains(a) {
			return true
		}
	}
	return false
}

// dial connects to a host on the public internet. The address checked is
// the one connected to: the check runs on each socket just before it
// connects, after the name was looked up.
func dial(ctx context.Context, network, address string) (net.Conn, error) {
	if TestDial != nil {
		return TestDial(ctx, address)
	}
	host, _, _ := net.SplitHostPort(address)
	d := net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second, Control: func(_, to string, _ syscall.RawConn) error {
		at, err := netip.ParseAddrPort(to)
		if err != nil || !publicAddress(at.Addr()) || nearby(at.Addr()) {
			return refusef("%s points at a private or local address", host)
		}
		return nil
	}}
	return d.DialContext(ctx, "tcp", address)
}

func tlsConfig() *tls.Config { return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: TestRoots} }

// web is everything a plugin can reach: the hosts its manifest lists.
type web struct {
	m       *Manifest
	secrets []secret
	cookies *cookies
	signIns *signIns
	list    *activityLog
	log     func(string)
	tell    func(message) // an event for the plugin

	mu       sync.Mutex
	fetching map[int64]context.CancelFunc
	sockets  map[int64]*socket
	received int64
}

// refuse puts why a request failed in its line of the list, and gives it.
func (w *web) refuse(e *Activity, err error) error {
	if r := refused(""); errors.As(err, &r) {
		w.list.refuse(e, w.hide(err.Error()))
		w.log(fmt.Sprintf("refused: %s: %s", e.Host, err))
	} else {
		w.list.note(e, w.hide(err.Error()))
	}
	return err
}

// hidden is what no log or answer may hold: the sensitive settings, and the
// tokens of sign-ins used in this run.
func (w *web) hidden() []secret { return append(slices.Clip(w.secrets), w.signIns.secrets()...) }

func (w *web) hide(s string) string { return hidden(w.hidden(), s) }

// site is a site's name as the list of connections shows it. The plugin can
// write a name of its own making only where it isn't let go.
func (w *web) site(origin string) string {
	if w.m.allows(origin) {
		return origin
	}
	return w.hide(origin)
}

// mask puts a sign-in's mark back wherever a site gives its token back, for
// tokens of at least so many characters: the plugin's code never reads one.
func (w *web) mask(b []byte, least int, fold bool) []byte {
	all := slices.DeleteFunc(w.signIns.secrets(), func(s secret) bool { return length(s.value) < least })
	return hide(all, b, fold, func(s secret) string { return "{{sign_in:" + s.key + "}}" })
}

// A token shorter than this is taken out of addresses and headers, not out
// of what a site answers, where the same letters may stand for anything.
const shortToken = 8

func originOf(u *url.URL) string {
	h := strings.ToLower(u.Hostname())
	if p := u.Port(); p != "" && p != "443" {
		h += ":" + p
	}
	return strings.ToLower(u.Scheme) + "://" + h
}

func bare(origin string) string {
	_, h, _ := strings.Cut(origin, "://")
	return h
}

var (
	headerName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]{1,64}$")
	// The headers the network connection owns.
	owned = []string{"host", "content-length", "connection", "transfer-encoding", "upgrade", "keep-alive", "te", "trailer", "expect"}
	// What a 1.0 plugin can't set either.
	owned10 = []string{"cookie", "cookie2", "origin", "referer", "user-agent", "via", "forwarded", "accept-encoding", "date"}
	methods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"}
)

// headers are the ones the plugin may send, as it wrote them: one of each
// name, the last given.
func (w *web) headers(pairs [][2]string, upgrade bool) http.Header {
	h := http.Header{}
	for _, p := range pairs {
		name, value, low := p[0], p[1], strings.ToLower(p[0])
		if !headerName.MatchString(name) || len(value) > 8192 || strings.ContainsAny(value, "\r\n\x00") ||
			slices.Contains(owned, low) || strings.HasPrefix(low, "proxy-") {
			continue
		}
		if upgrade && strings.HasPrefix(low, "sec-websocket-") {
			continue
		}
		if !w.m.v("1.1") && (slices.Contains(owned10, low) || strings.HasPrefix(low, "sec-") || strings.HasPrefix(low, "x-forwarded-")) {
			continue
		}
		dropHeader(h, low)
		if low == "user-agent" || low == "accept-encoding" {
			name = http.CanonicalHeaderKey(name) // where Go looks for them
		}
		h[name] = []string{value}
	}
	if _, ok := h["User-Agent"]; !ok {
		h["User-Agent"] = []string{""} // none, not Go's
		if !w.m.v("1.1") {
			h["User-Agent"] = []string{"Batiyao-AI-plugin/1 (+" + w.m.Repository + ")"}
		}
	}
	return h
}

func dropHeader(h http.Header, low string) {
	for k := range h {
		if strings.EqualFold(k, low) {
			delete(h, k)
		}
	}
}

func findHeader(h http.Header, low string) (string, string, bool) {
	for k, v := range h {
		if strings.EqualFold(k, low) && len(v) > 0 {
			return k, v[0], true
		}
	}
	return "", "", false
}

// secretsOut refuses a request that would take a sensitive setting or a
// sign-in's token to a host its sent_to doesn't list.
func (w *web) secretsOut(origin, address string, h http.Header, body []byte) error {
	var b strings.Builder
	b.WriteString(address)
	for k, v := range h {
		b.WriteString("\n" + k + ": " + v[0])
	}
	for _, s := range w.hidden() {
		if err := s.out(origin); err != nil && (s.in([]byte(b.String())) || s.in(body)) {
			return err
		}
	}
	return nil
}

// cookieRule keeps a Cookie header only when every cookie in it is the
// person's own for this site, or one the site itself gave this plugin.
func (w *web) cookieRule(origin string, h http.Header, e *Activity) {
	name, value, ok := findHeader(h, "cookie")
	if !ok || !w.m.v("1.1") {
		return
	}
	for _, pair := range strings.Split(value, ";") {
		if pair = strings.TrimSpace(pair); pair == "" {
			continue
		}
		_, v, _ := strings.Cut(pair, "=")
		own := slices.ContainsFunc(w.secrets, func(s secret) bool {
			return slices.Contains(s.sentTo, origin) && (s.value == v || strings.Contains(s.value, pair))
		})
		if !own && !w.cookies.has(origin, pair) {
			delete(h, name)
			why := "cookie not sent: you haven't signed in to " + bare(origin) + " through this plugin"
			w.list.note(e, why)
			w.log(why)
			return
		}
	}
}

// address checks where a request wants to go. The origin is as the list of
// connections shows it.
func (w *web) address(raw string, socket bool) (*url.URL, string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Scheme == "" || u.Opaque != "" {
		return nil, "an address that is not valid", refused("an address that is not valid is not in allowed_hosts")
	}
	want := "https"
	if socket {
		want = "wss"
	}
	origin := clip(originOf(u), 200)
	if u.User != nil || !plainHost(u.Host) || !strings.EqualFold(u.Scheme, want) || !w.m.allows(origin) {
		return nil, origin, refusef("%s is not in allowed_hosts", origin)
	}
	u.Fragment, u.RawFragment = "", ""
	return u, origin, nil
}

func clip(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}

type fetchRequest struct {
	ID       int64       `json:"id"`
	URL      string      `json:"url"`
	Method   string      `json:"method"`
	Headers  [][2]string `json:"headers"`
	Redirect string      `json:"redirect"`
}

type fetchAnswer struct {
	Status     int         `json:"status"`
	StatusText string      `json:"statusText"`
	Headers    [][2]string `json:"headers"`
	URL        string      `json:"url"`
	Redirected bool        `json:"redirected"`
}

// begin counts a request that is about to start, so one stopped at once is
// found; end is for when it is over. It is false when there are too many.
func (w *web) begin(ctx context.Context, id int64) (_ context.Context, end func(), ok bool) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(limits().CallSeconds)*time.Second)
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.fetching) >= limits().Fetches || w.fetching[id] != nil {
		cancel()
		return ctx, func() {}, false
	}
	w.fetching[id] = cancel
	return ctx, func() {
		w.mu.Lock()
		delete(w.fetching, id)
		w.mu.Unlock()
		cancel()
	}, true
}

// fetch makes one web request for the plugin and gives done its answer.
func (w *web) fetch(ctx context.Context, q fetchRequest, body []byte, done func(*fetchAnswer, []byte, error)) {
	u, origin, err := w.address(q.URL, false)
	e := w.list.add("fetch", w.site(origin))
	if err != nil {
		done(nil, nil, w.refuse(e, err))
		return
	}
	ctx, end, ok := w.begin(ctx, q.ID)
	if !ok {
		done(nil, nil, w.refuse(e, refusef("over %d requests at once", limits().Fetches)))
		return
	}
	go func() {
		a, data, err := w.request(ctx, q, body, u, origin, e)
		end() // before the plugin hears of it, and starts the next
		if err != nil {
			_ = w.refuse(e, err)
		}
		done(a, data, err)
	}()
}

func (w *web) request(ctx context.Context, q fetchRequest, body []byte, u *url.URL, origin string, e *Activity) (*fetchAnswer, []byte, error) {
	if !slices.Contains(methods, q.Method) {
		return nil, nil, refusef("%s is not allowed", clip(q.Method, 20))
	}
	if len(body) > limits().FetchSend {
		return nil, nil, refusef("a request is %s at most", mbWords(limits().FetchSend))
	}
	h := w.headers(q.Headers, false)
	if err := w.secretsOut(origin, u.String(), h, body); err != nil {
		return nil, nil, err
	}
	w.cookieRule(origin, h, e)
	if err := w.signedIn(ctx, origin, u, h, e); err != nil {
		return nil, nil, err
	}

	tr := &http.Transport{Proxy: nil, DialContext: dial, TLSClientConfig: tlsConfig(), TLSHandshakeTimeout: 15 * time.Second,
		DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 1 << 20}
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	method := q.Method
	for hop := 0; ; hop++ {
		w.list.moved(e, len(body), 0)
		a, data, next, err := w.hop(ctx, client, method, u, origin, h, body, q.Redirect)
		if err != nil {
			return nil, nil, err
		}
		if next == "" {
			a.Redirected = hop > 0
			w.list.moved(e, 0, len(data))
			w.maskAnswer(a)
			return a, w.mask(data, shortToken, false), nil
		}
		if hop >= maxRedirects {
			return nil, nil, refusef("over %d redirects", maxRedirects)
		}
		ref, err := u.Parse(next)
		if err != nil {
			return nil, nil, refusef("it redirected to an address that is not valid")
		}
		to, nextOrigin, err := w.address(ref.String(), false)
		if err != nil {
			return nil, nil, refusef("it redirected to %s, which is not in allowed_hosts", w.mask([]byte(nextOrigin), 1, true))
		}
		if a.Status == 303 && method != "HEAD" || (a.Status == 301 || a.Status == 302) && method == "POST" {
			method, body = "GET", nil
			dropHeader(h, "content-type")
		}
		// Each hop is its own site: settings, sign-ins and cookies are
		// checked again.
		if nextOrigin != origin {
			w.list.note(e, "redirected to "+bare(nextOrigin))
			if err := w.secretsOut(nextOrigin, to.String(), h, body); err != nil {
				return nil, nil, err
			}
			w.cookieRule(nextOrigin, h, e)
		}
		u, origin = to, nextOrigin
	}
}

// maskAnswer takes sign-ins' tokens out of everything but an answer's body.
func (w *web) maskAnswer(a *fetchAnswer) {
	a.URL, a.StatusText = string(w.mask([]byte(a.URL), 1, false)), string(w.mask([]byte(a.StatusText), 1, false))
	list := a.Headers[:0]
	for _, h := range a.Headers {
		// Names have been written small.
		if name := []byte(h[0]); bytes.Equal(w.mask(name, shortToken, true), name) {
			list = append(list, [2]string{h[0], string(w.mask([]byte(h[1]), 1, false))})
		}
	}
	a.Headers = list
}

// signedIn puts sign-ins' tokens in a request that has their marks.
func (w *web) signedIn(ctx context.Context, origin string, u *url.URL, h http.Header, e *Activity) error {
	address, used, err := w.signIns.fill(ctx, origin, u.String(), h)
	if err != nil || len(used) == 0 {
		return err
	}
	at, err := url.Parse(address)
	if err != nil {
		return refusef("a sign-in can only go in the path or the query")
	}
	*u = *at
	w.list.note(e, "sign-in used: "+strings.Join(used, ", "))
	return nil
}

// hop is one request and its answer, or where that sends it on to.
func (w *web) hop(ctx context.Context, client *http.Client, method string, u *url.URL, origin string, h http.Header, body []byte, redirect string) (*fetchAnswer, []byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return nil, nil, "", refusef("%s is not in allowed_hosts", origin)
	}
	if body != nil {
		req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	}
	req.Header = h.Clone()
	// With a sign-in, only what can be read here: a token given back is
	// looked for.
	if v, ok := req.Header["Accept-Encoding"]; !ok || v[0] != "identity" && len(w.signIns.secrets()) > 0 {
		req.Header["Accept-Encoding"] = []string{"gzip"}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, "", reachError(ctx, u, err)
	}
	defer resp.Body.Close()
	if w.m.v("1.1") {
		w.cookies.remember(origin, resp.Header["Set-Cookie"])
	}
	if next := resp.Header.Get("Location"); next != "" && redirect != "manual" && slices.Contains([]int{301, 302, 303, 307, 308}, resp.StatusCode) {
		if redirect == "error" {
			return nil, nil, "", refusef("it redirected, and the plugin said not to")
		}
		return &fetchAnswer{Status: resp.StatusCode}, nil, next, nil
	}
	tooBig := refusef("the answer is over %s", mbWords(limits().FetchAnswer))
	if resp.ContentLength > int64(limits().FetchAnswer) {
		return nil, nil, "", tooBig
	}
	var r io.Reader = resp.Body
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") && method != "HEAD" {
		z, err := gzip.NewReader(r)
		if err != nil && err != io.EOF {
			return nil, nil, "", errors.New(u.Hostname() + " didn't answer properly")
		}
		if err == nil {
			r = z
		}
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
	}
	data, err := io.ReadAll(io.LimitReader(r, int64(limits().FetchAnswer)+1))
	if len(data) > limits().FetchAnswer {
		return nil, nil, "", tooBig
	}
	if err != nil {
		return nil, nil, "", reachError(ctx, u, err)
	}
	a := &fetchAnswer{Status: resp.StatusCode, StatusText: strings.TrimSpace(strings.TrimPrefix(resp.Status, fmt.Sprint(resp.StatusCode))), URL: u.String()}
	for k, vs := range resp.Header {
		low := strings.ToLower(k)
		if low == "set-cookie" && !w.m.v("1.1") {
			continue // 1.0 never shows a plugin the cookies a site set
		}
		for _, v := range vs {
			a.Headers = append(a.Headers, [2]string{low, v})
		}
	}
	return a, data, "", nil
}

// reachError is why nothing came back, without the address's path or query.
func reachError(ctx context.Context, u *url.URL, err error) error {
	r := refused("")
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	switch {
	case errors.As(err, &r):
		return r
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return refusef("it took too long")
	case ctx.Err() != nil:
		return errors.New("the request was stopped")
	case errors.As(err, &dns) && dns.IsNotFound:
		return errors.New(u.Hostname() + " doesn't exist")
	case errors.As(err, &cert):
		return errors.New(u.Hostname() + "'s certificate isn't valid")
	}
	return errors.New("couldn't reach " + u.Hostname())
}

func (w *web) abort(id int64) {
	w.mu.Lock()
	cancel := w.fetching[id]
	delete(w.fetching, id) // the plugin has moved on: its place is free
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// --- WebSockets -----------------------------------------------------------

type socketRequest struct {
	ID        int64       `json:"id"`
	URL       string      `json:"url"`
	Protocols []string    `json:"protocols"`
	Headers   [][2]string `json:"headers"`
}

type outMessage struct {
	text bool
	data []byte
}

type goodbye struct {
	code   int
	reason string
}

type socket struct {
	id     int64
	origin string
	entry  *Activity // its line in the list
	list   *activityLog
	cancel context.CancelFunc
	conn   *websocket.Conn
	out    chan outMessage
	bye    chan goodbye // the plugin's close, after what it sent
	idle   *time.Timer
	over   sync.Once

	waiting atomic.Int64 // bytes not sent yet
	sending sync.Mutex   // held until the plugin is told a message has gone

	mu     sync.Mutex
	closed bool // by this side
	code   int
	reason string
	asked  *goodbye // the plugin's own close, if it asked for one
}

func (w *web) socketEvent(id int64, e string, more map[string]any, buf []byte) {
	m := map[string]any{"t": "ws", "id": id, "e": e}
	for k, v := range more {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	w.tell(message{json: b, buf: buf})
}

func (w *web) socketFailed(id int64, status int, reason string) {
	w.mu.Lock()
	delete(w.sockets, id)
	w.mu.Unlock()
	w.socketEvent(id, "error", nil, nil)
	more := map[string]any{"code": 1006, "reason": reason, "wasClean": false}
	if status > 0 {
		more["status"] = status
	}
	w.socketEvent(id, "close", more, nil)
}

// connect opens a WebSocket for the plugin. The socket is known from now
// on, so one closed at once is found.
func (w *web) connect(ctx context.Context, q socketRequest) {
	u, origin, err := w.address(q.URL, true)
	e := w.list.add("websocket", w.site(origin))
	if !w.m.v("1.1") {
		err = refusef("WebSockets need plugin spec 1.1")
	}
	if err != nil {
		_ = w.refuse(e, err)
		w.socketFailed(q.ID, 0, "")
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &socket{id: q.ID, origin: origin, entry: e, list: w.list, cancel: cancel, out: make(chan outMessage, 1024), bye: make(chan goodbye, 1)}
	w.mu.Lock()
	full := len(w.sockets) >= limits().Sockets || w.sockets[q.ID] != nil
	if !full {
		w.sockets[q.ID] = s
	}
	w.mu.Unlock()
	if full {
		cancel()
		_ = w.refuse(e, refusef("over %d live connections at once", limits().Sockets))
		w.socketEvent(q.ID, "error", nil, nil)
		w.socketEvent(q.ID, "close", map[string]any{"code": 1006, "reason": "", "wasClean": false}, nil)
		return
	}
	go func() {
		defer cancel()
		w.open(ctx, s, q, u)
	}()
}

// open connects one WebSocket and stays with it until it closes. The
// plugin isn't told why one was refused, as in browsers, but for a sign-in.
func (w *web) open(ctx context.Context, s *socket, q socketRequest, u *url.URL) {
	origin := s.origin
	fail := func(err error, reason string) {
		_ = w.refuse(s.entry, err)
		w.socketFailed(q.ID, 0, clipBytes(reason, 123))
	}
	h := w.headers(q.Headers, true)
	if err := w.secretsOut(origin, u.String()+"\n"+strings.Join(q.Protocols, "\n"), h, nil); err != nil {
		fail(err, "")
		return
	}
	w.cookieRule(origin, h, s.entry)
	if err := w.signedIn(ctx, origin, u, h, s.entry); err != nil {
		fail(err, said(err))
		return
	}
	d := websocket.Dialer{NetDialContext: dial, TLSClientConfig: tlsConfig(), HandshakeTimeout: 30 * time.Second, Subprotocols: q.Protocols}
	conn, resp, err := d.DialContext(ctx, u.String(), h)
	if resp != nil {
		w.cookies.remember(origin, resp.Header["Set-Cookie"])
	}
	if err == nil && conn.Subprotocol() != "" && !slices.Contains(q.Protocols, conn.Subprotocol()) {
		_ = conn.Close()
		err = refusef("the site answered with a protocol the plugin didn't ask for")
	}
	switch {
	case err != nil && ctx.Err() != nil: // the plugin gave up
		w.socketFailed(q.ID, 0, "")
		return
	case errors.Is(err, websocket.ErrBadHandshake) && resp != nil:
		w.list.note(s.entry, fmt.Sprintf("it answered %d", resp.StatusCode))
		w.log(fmt.Sprintf("%s answered %d", bare(origin), resp.StatusCode))
		w.socketFailed(q.ID, resp.StatusCode, "")
		return
	case err != nil:
		fail(reachError(ctx, u, err), "")
		return
	}
	defer conn.Close()
	conn.SetReadLimit(int64(limits().Message))
	s.mu.Lock()
	s.conn = conn
	closed := s.closed
	s.mu.Unlock()
	if closed {
		w.socketFailed(q.ID, 0, "")
		return
	}
	s.idle = time.AfterFunc(socketIdle(), func() { s.stop(1008, "idle too long") })
	defer s.idle.Stop()
	w.socketEvent(q.ID, "open", map[string]any{"protocol": conn.Subprotocol()}, nil)
	go s.write(ctx, w)

	for {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			w.gone(s, err)
			return
		}
		s.idle.Reset(socketIdle())
		w.list.moved(s.entry, 0, len(data))
		w.mu.Lock()
		w.received += int64(len(data))
		over := w.received > int64(limits().SocketReceive)
		w.mu.Unlock()
		if over {
			s.stop(1008, "over "+mbWords(limits().SocketReceive)+" in one call")
			continue
		}
		s.mu.Lock()
		closed := s.closed
		s.mu.Unlock()
		if !closed {
			w.socketEvent(q.ID, "message", map[string]any{"text": kind == websocket.TextMessage}, w.mask(data, shortToken, false))
		}
	}
}

// gone tells the plugin its socket has closed, and which side closed it.
func (w *web) gone(s *socket, err error) {
	s.over.Do(func() {
		w.mu.Lock()
		delete(w.sockets, s.id)
		w.mu.Unlock()
		s.mu.Lock()
		more := map[string]any{"code": s.code, "reason": s.reason, "wasClean": true}
		mine := s.closed
		s.closed = true
		s.mu.Unlock()
		// The last message that went out is counted before the close is told.
		_ = s.conn.Close()
		s.sending.Lock()
		defer s.sending.Unlock()
		var ce *websocket.CloseError
		if !mine {
			switch {
			case errors.Is(err, websocket.ErrReadLimit):
				why := "a message over " + mbWords(limits().Message)
				more["code"], more["reason"] = 1009, why
				w.list.note(s.entry, "closed: "+why)
			case errors.As(err, &ce) && ce.Code != websocket.CloseAbnormalClosure:
				more["code"], more["reason"] = ce.Code, string(w.mask([]byte(ce.Text), 1, false))
			default:
				more["code"], more["reason"], more["wasClean"] = 1006, "", false
				w.socketEvent(s.id, "error", nil, nil)
			}
		}
		w.socketEvent(s.id, "close", more, nil)
		s.cancel()
	})
}

func (s *socket) write(ctx context.Context, w *web) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-s.out:
			if !s.put(w, m) {
				return
			}
		case b := <-s.bye:
			// All it sent before is in s.out by now.
			for len(s.out) > 0 && ctx.Err() == nil {
				if !s.put(w, <-s.out) {
					return
				}
			}
			s.end(b.code, b.reason)
			return
		}
	}
}

// put sends one message, and says whether the socket still works.
func (s *socket) put(w *web, m outMessage) bool {
	s.sending.Lock()
	defer s.sending.Unlock()
	kind := websocket.BinaryMessage
	if m.text {
		kind = websocket.TextMessage
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(time.Minute))
	if s.conn.WriteMessage(kind, m.data) != nil {
		_ = s.conn.Close() // the reader notices
		return false
	}
	w.list.moved(s.entry, len(m.data), 0)
	s.waiting.Add(-int64(len(m.data)))
	s.idle.Reset(socketIdle())
	w.socketEvent(s.id, "sent", map[string]any{"n": len(m.data)}, nil)
	return true
}

// finish closes the socket as the plugin asked: once what it sent before has
// gone out, as in browsers.
func (s *socket) finish(code int, reason string) {
	s.mu.Lock()
	wait := s.conn != nil && !s.closed && s.asked == nil && s.waiting.Load() > 0
	if wait {
		s.asked = &goodbye{code, reason}
		s.bye <- *s.asked
	}
	s.mu.Unlock()
	if !wait {
		s.end(code, reason)
	}
}

// stop is end for a limit, which the list tells of.
func (s *socket) stop(code int, reason string) {
	s.list.note(s.entry, "closed: "+reason)
	s.end(code, reason)
}

// end closes the socket from this side.
func (s *socket) end(code int, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed, s.code, s.reason = true, code, reason
	if s.conn == nil {
		s.cancel() // still connecting: given up
		return
	}
	_ = s.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, clipBytes(reason, 120)), time.Now().Add(time.Second))
	conn := s.conn
	time.AfterFunc(5*time.Second, func() { _ = conn.Close() }) // the site may never answer
}

func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

func (w *web) socket(id int64) *socket {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sockets[id]
}

func (w *web) send(id int64, text bool, data []byte) {
	s := w.socket(id)
	if s == nil {
		return
	}
	if len(data) > limits().Message {
		s.stop(1009, "a message over "+mbWords(limits().Message))
		return
	}
	if w.held(s, data) {
		s.end(1008, "refused") // the list has why
		return
	}
	if s.waiting.Add(int64(len(data))) > maxWaiting {
		s.stop(1008, "too much waiting to be sent")
		return
	}
	select {
	case s.out <- outMessage{text, data}:
	default:
		s.stop(1008, "too many messages waiting")
	}
}

// held says whether data holds something that may not go to a socket's site.
func (w *web) held(s *socket, data []byte) bool {
	for _, x := range w.hidden() {
		if err := x.out(s.origin); err != nil && x.in(data) {
			_ = w.refuse(s.entry, err)
			return true
		}
	}
	return false
}

func (w *web) close(id int64, code int, reason string) {
	if s := w.socket(id); s != nil {
		if code != 1000 && (code < 3000 || code > 4999) {
			code = 1000
		}
		if w.held(s, []byte(reason)) {
			code, reason = 1008, "refused"
		}
		s.finish(code, reason)
	}
}

// stop ends everything: requests, and sockets with 1001.
func (w *web) stop() {
	w.mu.Lock()
	var ss []*socket
	for _, s := range w.sockets {
		ss = append(ss, s)
	}
	for _, c := range w.fetching {
		c()
	}
	w.mu.Unlock()
	for _, s := range ss {
		b := goodbye{1001, "switched off"}
		s.mu.Lock()
		if s.asked != nil {
			b = *s.asked // it was closing already
		}
		s.mu.Unlock()
		s.end(b.code, b.reason)
	}
}
