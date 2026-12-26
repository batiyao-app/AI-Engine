package plugin

import (
	"compress/gzip"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestPublicAddresses(t *testing.T) {
	for _, a := range []string{"8.8.8.8", "1.1.1.1", "172.15.0.1", "172.32.0.1", "100.63.0.1", "2606:4700::1111", "64:ff9b::808:808", "2002:808:808::1", "::ffff:8.8.8.8", "2a00::1"} {
		if !publicAddress(netip.MustParseAddr(a)) {
			t.Errorf("%s is public", a)
		}
	}
	for _, a := range []string{"127.0.0.1", "127.8.8.8", "0.0.0.0", "0.1.2.3", "10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.1", "169.254.169.254", "100.64.0.1", "192.0.0.1", "192.0.2.1", "198.18.0.1",
		"198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "255.255.255.255", "::", "::1", "fe80::1", "fe80::1%en0", "fc00::1", "fd12::1", "fec0::1", "ff02::1", "::ffff:127.0.0.1", "::ffff:192.168.1.1", "::127.0.0.1",
		"64:ff9b::7f00:1", "64:ff9b::c0a8:101", "64:ff9b:1::1", "2002:7f00:1::1", "2002:c0a8:101::1", "2001::1", "2001:db8::1", "100::1", "3fff::1"} {
		if publicAddress(netip.MustParseAddr(a)) {
			t.Errorf("%s isn't public", a)
		}
	}
	list, _ := net.InterfaceAddrs()
	for _, a := range list {
		if p, err := netip.ParsePrefix(a.String()); err == nil && !nearby(p.Addr()) {
			t.Errorf("%s is this computer", p.Addr())
		}
	}
	if nearby(netip.MustParseAddr("8.8.8.8")) {
		t.Error("8.8.8.8 isn't nearby")
	}
}

// Names that lead home are refused at the connection itself, whatever a
// lookup said before.
func TestDialRefusesHome(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	for _, h := range []string{"localhost", "127.0.0.1", "::1", "::ffff:127.0.0.1", "0.0.0.0"} {
		c, err := dial(context.Background(), "tcp", net.JoinHostPort(h, port))
		if err == nil {
			c.Close()
			t.Errorf("connected to %s", h)
		} else if !strings.Contains(err.Error(), "private or local") {
			t.Errorf("%s: %v", h, err)
		}
	}
}

// site is a pretend internet: every host on it is one test server, which
// sees the name it was reached by.
type site struct {
	mu   sync.Mutex
	seen []*http.Request
	body [][]byte
}

func (s *site) last() (*http.Request, []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.seen) == 0 {
		return nil, nil
	}
	return s.seen[len(s.seen)-1], s.body[len(s.body)-1]
}

func (s *site) count() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.seen) }

func internet(t *testing.T, h http.HandlerFunc) *site {
	t.Helper()
	s := &site{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.seen, s.body = append(s.seen, r.Clone(context.Background())), append(s.body, b)
		s.mu.Unlock()
		h(w, r)
	}))
	srv.StartTLS()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	TestRoots = roots
	TestDial = func(ctx context.Context, address string) (net.Conn, error) {
		if strings.HasPrefix(address, "gone.") {
			return nil, &net.DNSError{Err: "no such host", Name: "gone", IsNotFound: true}
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
	t.Cleanup(func() { TestDial, TestRoots = nil, nil; srv.CloseClientConnections(); srv.Close() })
	return s
}

// The test server's certificate is for example.com and *.example.com.
func webPlugin(js string) Running {
	p := testPlugin(js)
	p.Manifest.Hosts = []Host{{Origin: "https://example.com", Purpose: "a"}, {Origin: "https://b.example.com", Purpose: "b"}, {Origin: "wss://example.com", Purpose: "c"}, {Origin: "https://gone.example.com", Purpose: "d"}}
	p.Manifest.Settings = []Setting{{Key: "session", Type: "string", Title: "Session", Sensitive: true, SentTo: []string{"https://example.com"}}, {Key: "city", Type: "string", Title: "City"}, {Key: "count", Type: "number", Title: "Count", Default: json.RawMessage(`3`)}}
	p.Settings = map[string]json.RawMessage{"session": json.RawMessage(`"s3cret/ value"`), "city": json.RawMessage(`"Pune"`)}
	return p
}

const fetchBody = `
const r = await fetch(args.url, args.init);
return JSON.stringify([r.status, r.statusText, r.url, r.redirected, r.headers.get('x-a'), r.headers.getSetCookie(), await r.text()]);`

func TestFetch(t *testing.T) {
	s := internet(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/to":
			w.Header().Set("Location", r.URL.Query().Get("u"))
			c := 302
			fmt.Sscan(r.URL.Query().Get("c"), &c)
			w.WriteHeader(c)
		case "/loop":
			w.Header().Set("Location", "/loop")
			w.WriteHeader(302)
		case "/gzip":
			w.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			fmt.Fprint(z, "unpacked")
			z.Close()
		case "/bomb":
			w.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			z.Write(make([]byte, 60<<20))
			z.Close()
		case "/big":
			w.Write(make([]byte, 51<<20))
		case "/cookie":
			w.Header().Add("Set-Cookie", "id=42; Path=/; HttpOnly")
			w.Header().Add("Set-Cookie", "t=x")
		case "/drop":
			panic(http.ErrAbortHandler)
		default:
			w.Header().Set("X-A", "1")
			w.WriteHeader(203)
			fmt.Fprint(w, r.Method+" "+r.Host+r.URL.RequestURI())
		}
	})
	r := running(t, webPlugin(serving(fetchBody)))
	get := func(url string, init any) string {
		return words(r.tool(t, map[string]any{"url": url, "init": init}))
	}
	want := func(url string, init any, answer string) {
		t.Helper()
		if got := get(url, init); got != answer {
			t.Errorf("%s %v:\n got %s\nwant %s", url, init, got, answer)
		}
	}
	type m = map[string]any
	want("https://example.com/p?q=1#frag", nil, `[203,"Non-Authoritative Information","https://example.com/p?q=1",false,"1",[],"GET example.com/p?q=1"]`)
	if q, _ := s.last(); len(q.Header) != 2 || q.Header.Get("Connection") != "close" || q.Header.Get("Accept-Encoding") != "gzip" || q.Header.Get("User-Agent") != "" {
		t.Errorf("it added headers of its own: %v", q.Header)
	}

	// Only the hosts it lists, only https.
	before := s.count()
	for u, why := range map[string]string{
		"https://evil.example.com/":       "not in allowed_hosts",
		"https://example.com.evil.net/":   "not in allowed_hosts",
		"https://example.com:8443/":       "not in allowed_hosts",
		"http://example.com/":             "Http://example.com is not in allowed_hosts.",
		"https://example.com@evil.net/":   "https://evil.net is not in allowed_hosts",
		"https://me:x@example.com/":       "Https://example.com is not in allowed_hosts.",
		"https://evil.net\\@example.com/": "https://evil.net is not in allowed_hosts",
		"file:///etc/passwd":              "not valid",
		"data:text/plain,x":               "not valid",
		"https://":                        "That address is not valid.",
		"https://127.0.0.1/":              "not in allowed_hosts",
		"https://api.batiyao.com/":        "not in allowed_hosts",
		"//evil.net/x":                    "Https://evil.net is not in allowed_hosts.",
	} {
		if got := get(u, nil); !strings.HasPrefix(got, "! TypeError") || !strings.Contains(strings.ToLower(got), strings.ToLower(why)) {
			t.Errorf("%s: %s, want %s", u, got, why)
		}
	}
	if s.count() != before {
		t.Error("a refused request went out")
	}
	if got := get("https://gone.example.com/", nil); got != "! TypeError: gone.example.com doesn't exist." {
		t.Error(got)
	}
	if got := get("https://example.com/drop?token=abc", nil); got != "! TypeError: Couldn't reach example.com." {
		t.Error(got)
	}

	// Headers go as written, but for the connection's own.
	get("https://example.com/h", m{"method": "POST", "body": "héllo", "headers": m{"X-Mine": "1", "User-Agent": "me", "Origin": "https://o", "Host": "evil.net", "Content-Length": "9999", "Connection": "x", "Proxy-Authorization": "y", "Transfer-Encoding": "chunked"}})
	q, body := s.last()
	if q.Host != "example.com" || q.ContentLength != 6 || string(body) != "héllo" || q.UserAgent() != "me" || q.Header.Get("X-Mine") != "1" || q.Header.Get("Origin") != "https://o" || q.Header.Get("Proxy-Authorization") != "" || q.Header.Get("Content-Type") != "text/plain;charset=UTF-8" {
		t.Errorf("headers: %v, host %s, length %d, body %q", q.Header, q.Host, q.ContentLength, body)
	}

	// Redirects: each hop checked again.
	want("https://example.com/to?u=/x", nil, `[203,"Non-Authoritative Information","https://example.com/x",true,"1",[],"GET example.com/x"]`)
	want("https://example.com/to?u=https://b.example.com/y", nil, `[203,"Non-Authoritative Information","https://b.example.com/y",true,"1",[],"GET b.example.com/y"]`)
	want("https://example.com/to?u=/x&c=307", m{"method": "PUT", "body": "z"}, `[203,"Non-Authoritative Information","https://example.com/x",true,"1",[],"PUT example.com/x"]`)
	want("https://example.com/to?u=/x&c=303", m{"method": "POST", "body": "z"}, `[203,"Non-Authoritative Information","https://example.com/x",true,"1",[],"GET example.com/x"]`)
	want("https://example.com/to?u=/x", m{"redirect": "manual"}, `[302,"Found","https://example.com/to?u=/x",false,null,[],""]`)
	before = s.count()
	for u, why := range map[string]string{
		"https://example.com/to?u=https://evil.net/":  "https://evil.net",
		"https://example.com/to?u=http://127.0.0.1/":  "http://127.0.0.1",
		"https://example.com/to?u=http://example.com": "http://example.com",
	} {
		if got := get(u, nil); got != "! TypeError: It redirected to "+why+", which is not in allowed_hosts." {
			t.Errorf("%s: %s", u, got)
		}
	}
	if s.count() != before+3 {
		t.Errorf("%d requests went out, not 3", s.count()-before)
	}
	if got := get("https://example.com/loop", nil); got != "! TypeError: Over 5 redirects." {
		t.Error(got)
	}
	if got := get("https://example.com/to?u=/x", m{"redirect": "error"}); !strings.Contains(got, "said not to") {
		t.Error(got)
	}

	// Sizes, and packed answers.
	want("https://example.com/gzip", nil, `[200,"OK","https://example.com/gzip",false,null,[],"unpacked"]`)
	for _, u := range []string{"https://example.com/big", "https://example.com/bomb"} {
		if got := get(u, nil); !strings.Contains(got, "over 50 MB") {
			t.Errorf("%s: %.200s", u, got)
		}
	}
	if got := get("https://example.com/x", m{"method": "TRACE"}); !strings.Contains(got, "TRACE is not allowed") {
		t.Error(got)
	}
	want("https://example.com/cookie", nil, `[200,"OK","https://example.com/cookie",false,null,["id=42; Path=/; HttpOnly","t=x"],""]`)
}

// A sensitive setting reaches only the hosts it is for, and a cookie only
// the site it belongs to.
func TestSecretsAndCookies(t *testing.T) {
	s := internet(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/to" {
			w.Header().Set("Location", r.URL.Query().Get("u"))
			w.WriteHeader(307)
			return
		}
		if r.URL.Path == "/login" {
			w.Header().Add("Set-Cookie", "id=42; Secure")
		}
		fmt.Fprint(w, r.Header.Get("Cookie"))
	})
	dir := t.TempDir()
	p := webPlugin(serving(`
const secret = batiyao.plugin.config.session;
const init = { method: args.method, headers: {}, redirect: args.redirect };
let url = args.url;
if (args.put === 'header') init.headers.Authorization = 'Bearer ' + secret;
if (args.put === 'url') url += '?k=' + encodeURIComponent(secret);
if (args.put === 'query') url += '?' + new URLSearchParams({ k: secret });
if (args.put === 'path') url += secret;
if (args.put === 'body') { init.method = 'POST'; init.body = 'x=' + secret; }
if (args.put === 'lower') url += '?k=' + encodeURIComponent(secret).toLowerCase().replace('s', '%73');
if (args.put === 'json') { init.method = 'POST'; init.body = JSON.stringify({ secret }); }
if (args.cookie) init.headers.Cookie = args.cookie.replace('SECRET', secret);
return (await (await fetch(url, init)).text()).replace(secret, 'THE SECRET');`)) // an answer that holds it isn't given
	p.Data = dir
	r := running(t, p)
	do := func(a map[string]any) string { return words(r.tool(t, a)) }
	for _, put := range []string{"header", "url", "query", "path", "body", "json", "lower"} {
		before := s.count()
		if got := do(map[string]any{"url": "https://example.com/", "put": put}); strings.HasPrefix(got, "!") || s.count() != before+1 {
			t.Errorf("%s to its own host: %s", put, got)
		}
		before = s.count()
		if got := do(map[string]any{"url": "https://b.example.com/", "put": put}); !strings.Contains(got, `TypeError: The setting "session" may not be sent to b.example.com.`) || s.count() != before {
			t.Errorf("%s to another host: %s", put, got)
		}
	}
	// It doesn't follow a redirect either.
	before := s.count()
	if got := do(map[string]any{"url": "https://example.com/to?u=https://b.example.com/", "put": "header"}); !strings.Contains(got, "may not be sent to b.example.com") || s.count() != before+1 {
		t.Errorf("redirected: %s", got)
	}

	for _, c := range []struct{ url, cookie, want string }{
		{"https://example.com/", "session=SECRET", "session=THE SECRET"}, // the person's own, for this site
		{"https://b.example.com/", "id=1", ""},                           // nobody's
		{"https://example.com/", "id=42", ""},                            // not set yet
		{"https://example.com/login", "", ""},                            // sets id=42
		{"https://example.com/", "id=42", "id=42"},
		{"https://example.com/", "id=42; session=SECRET", "id=42; session=THE SECRET"},
		{"https://example.com/", "id=42; other=1", ""}, // one that isn't: none go
		{"https://example.com/", "id=43", ""},
		{"https://b.example.com/", "id=42", ""}, // another site's
	} {
		if got := do(map[string]any{"url": c.url, "cookie": c.cookie}); got != c.want {
			t.Errorf("%s with %q: %q, want %q", c.url, c.cookie, got, c.want)
		}
	}
	// The next request's process still knows the site's cookie.
	r2 := running(t, p)
	if got := words(r2.tool(t, map[string]any{"url": "https://example.com/", "cookie": "id=42"})); got != "id=42" {
		t.Errorf("in a new process: %q", got)
	}
}

func TestOldSpecAndOwnFiles(t *testing.T) {
	s := internet(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "a=b")
		fmt.Fprint(w, "ok")
	})
	p := webPlugin(serving(`
if (args.file) { const r = await fetch(args.file); return [r.status, await r.text()].join(' '); }
const r = await fetch('https://example.com/', { headers: { Cookie: 'a=b', Referer: 'x', 'User-Agent': 'y', 'Sec-Fetch-Mode': 'z', 'Accept-Encoding': 'br', Date: 'd', 'X-Ok': '1' } });
return r.headers.getSetCookie().length;`))
	p.Manifest.Spec = "1.0"
	p.Manifest.Files = append(p.Manifest.Files, "dist/words.json")
	p.Files["dist/words.json"] = []byte(`{"a":1}`)
	p.Files["secret.txt"] = []byte("not listed")
	r := running(t, p)
	if got := words(r.tool(t, map[string]any{})); got != "0" {
		t.Errorf("1.0 sees Set-Cookie: %s", got)
	}
	q, _ := s.last()
	if q.Header.Get("Cookie")+q.Header.Get("Referer")+q.Header.Get("Sec-Fetch-Mode")+q.Header.Get("Date") != "" || q.Header.Get("Accept-Encoding") == "br" || !strings.HasPrefix(q.UserAgent(), "Batiyao-AI-plugin/1 ") || q.Header.Get("X-Ok") != "1" {
		t.Errorf("1.0 sent %v", q.Header)
	}
	for f, want := range map[string]string{"dist/words.json": `200 {"a":1}`, "./dist/words.json": `200 {"a":1}`, "/dist/words.json": `200 {"a":1}`, "dist/w%6Frds.json?x#y": `200 {"a":1}`, "https://plugin.invalid/dist/words.json": `200 {"a":1}`, "secret.txt": "404 ", "../secret.txt": "404 ", "/etc/passwd": "404 "} {
		if got := words(r.tool(t, map[string]any{"file": f})); !strings.HasPrefix(got, want) {
			t.Errorf("%s: %s, want %s", f, got, want)
		}
	}
	if s.count() != 1 {
		t.Error("its own files were looked for on the web")
	}
}

func TestFetchTogetherAndStopped(t *testing.T) {
	hold := make(chan struct{})
	s := internet(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/wait" {
			select {
			case <-hold:
			case <-r.Context().Done():
			}
		}
		fmt.Fprint(w, "ok")
	})
	r := running(t, webPlugin(serving(`
if (args.many) {
  const all = await Promise.allSettled(Array.from({ length: 8 }, () => fetch('https://example.com/wait')));
  return all.map((x) => x.status === 'fulfilled' ? 'ok' : x.reason.message).sort().join('|');
}
const c = new AbortController();
setTimeout(() => c.abort(), 50);
try { await fetch('https://example.com/wait', { signal: c.signal }); } catch (e) { return e.name; }`)))
	// More than fit at once, one after the other: each gives its place back.
	for range 8 {
		if got := words(r.tool(t, map[string]any{})); got != "AbortError" {
			t.Error(got)
		}
	}
	go func() {
		for i := 0; i < 200 && s.count() < 14; i++ {
			time.Sleep(10 * time.Millisecond)
		}
		close(hold)
	}()
	if got := words(r.tool(t, map[string]any{"many": true})); got != "Over 6 requests at once.|Over 6 requests at once.|ok|ok|ok|ok|ok|ok" {
		t.Error(got)
	}
}

func TestWebSocket(t *testing.T) {
	up := websocket.Upgrader{Subprotocols: []string{"chat"}, CheckOrigin: func(*http.Request) bool { return true }}
	closed := make(chan int, 10)
	s := internet(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/no":
			w.WriteHeader(503)
			return
		case "/to":
			w.Header().Set("Location", "https://example.com/ok")
			w.WriteHeader(302)
			return
		}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			k, b, err := c.ReadMessage()
			if err != nil {
				if ce, ok := err.(*websocket.CloseError); ok {
					closed <- ce.Code
				}
				return
			}
			switch string(b) {
			case "bye":
				_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "done"), time.Now().Add(time.Second))
				return
			case "big":
				_ = c.WriteMessage(websocket.BinaryMessage, make([]byte, 1<<20+1))
			case "drop":
				return
			case "lots":
				for i := 0; i < 52; i++ {
					if c.WriteMessage(websocket.BinaryMessage, make([]byte, 1<<20)) != nil {
						return
					}
				}
			default:
				_ = c.WriteMessage(k, append([]byte("echo "), b...))
			}
		}
	})
	r := running(t, webPlugin(serving(`
const got = [];
const w = new WebSocket(args.url, args.protocols, { headers: args.headers });
if (args.buffer) w.binaryType = 'arraybuffer';
if (args.quit) w.close();
w.onopen = () => { got.push('open ' + w.protocol + w.readyState); for (const s of args.send ?? []) w.send(s.bytes ? new Uint8Array(s.bytes) : s === 'SECRET' ? 'x ' + batiyao.plugin.config.session : s === 'HUGE' ? 'x'.repeat((1 << 20) + 1) : s); };
let n = 0;
w.addEventListener('message', async (e) => {
  if (args.lots) { n++; return; }
  got.push(typeof e.data === 'string' ? e.data : (e.data instanceof Blob ? 'blob ' : 'buffer ') + [...new Uint8Array(e.data instanceof Blob ? await e.data.arrayBuffer() : e.data)].slice(5));
  if (args.close && got.length > args.send.length) w.close(args.close, 'enough');
});
w.onerror = () => got.push('error');
await new Promise((r) => { w.onclose = (e) => { got.push(['close', e.code, e.reason, e.wasClean, e.status].join()); r(); }; });
if (args.lots) got.push(n > 40 && n <= 50);
return got.join('|') + w.readyState + w.bufferedAmount;`)))
	type m = map[string]any
	want := func(a m, answer string) {
		t.Helper()
		if got := words(r.tool(t, a)); got != answer {
			t.Errorf("%v:\n got %s\nwant %s", a, got, answer)
		}
	}
	want(m{"url": "wss://example.com/ok", "protocols": []string{"chat"}, "send": []any{"hé", m{"bytes": []int{1, 2}}}, "close": 4000}, "open chat1|echo hé|blob 1,2|close,4000,enough,true,30")
	if c := <-closed; c != 4000 {
		t.Errorf("the site heard %d", c)
	}
	want(m{"url": "https://example.com/ok", "send": []any{m{"bytes": []int{7}}}, "buffer": true, "close": 1000}, "open 1|buffer 7|close,1000,enough,true,30")
	want(m{"url": "wss://example.com/ok", "send": []any{"bye"}}, "open 1|close,4001,done,true,30")
	want(m{"url": "wss://example.com/ok", "send": []any{"drop"}}, "open 1|error|close,1006,,false,030")
	want(m{"url": "wss://example.com/ok", "send": []any{"big"}}, "open 1|close,1009,a message over 1 MB,true,30")
	want(m{"url": "wss://example.com/ok", "send": []any{"HUGE"}}, "open 1|close,1009,a message over 1 MB,true,31048577")
	want(m{"url": "wss://example.com/ok", "send": []any{"lots"}, "lots": true}, "open 1|close,1008,over 50 MB in one call,true,|true30")
	want(m{"url": "wss://example.com/no"}, "error|close,1006,,false,50330")
	want(m{"url": "wss://example.com/to"}, "error|close,1006,,false,30230")
	want(m{"url": "wss://b.example.com/"}, "! SecurityError: Wss://b.example.com is not in allowed_hosts.")
	want(m{"url": "wss://example.com/x#y"}, "! SyntaxError: A WebSocket address has no #fragment.")
	want(m{"url": "nowhere"}, `! SyntaxError: "nowhere" is not a valid address.`)
	want(m{"url": "wss://example.com/ok", "quit": true}, "error|close,1006,,false,030")
	want(m{"url": "ws://example.com/ok"}, "! SyntaxError: Only wss:// addresses can be reached.")
	// The secret isn't for wss://example.com: it never leaves.
	want(m{"url": "wss://example.com/ok", "send": []any{"SECRET"}}, "open 1|close,1008,refused,true,3"+fmt.Sprint(len("x s3cret/ value")))
	want(m{"url": "wss://example.com/ok", "headers": m{"X-A": "1", "Sec-WebSocket-Key": "bad", "Cookie": "a=b"}, "send": []any{"bye"}}, "open 1|close,4001,done,true,30")
	if q, _ := s.last(); q.Header.Get("X-A") != "1" || q.Header.Get("Sec-WebSocket-Key") == "bad" || q.Header.Get("Cookie") != "" || q.UserAgent() != "" {
		t.Errorf("upgrade headers %v", q.Header)
	}
}

// What a plugin sent before it closed still goes out first, as in browsers.
func TestSocketSendsBeforeClosing(t *testing.T) {
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	heard := make(chan string, 100)
	internet(t, func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		n := 0
		for {
			_, _, err := c.ReadMessage()
			if err != nil {
				var ce *websocket.CloseError
				if errors.As(err, &ce) {
					heard <- fmt.Sprintf("%d, then %d %s", n, ce.Code, ce.Text)
				} else {
					heard <- fmt.Sprintf("%d, then %v", n, err)
				}
				return
			}
			n++
		}
	})
	r := running(t, webPlugin(serving(`
const w = new WebSocket('wss://example.com/ok');
w.onopen = () => { for (let i = 0; i < 20; i++) w.send(new Uint8Array(200000)); w.close(4000, 'bye'); };
return await new Promise((r) => { w.onclose = (e) => r([e.code, e.reason, e.wasClean, w.bufferedAmount].join()); });`)))
	for range 5 {
		if got := words(r.tool(t, map[string]any{})); got != "4000,bye,true,0" {
			t.Errorf("the plugin heard %s", got)
		}
		if got := <-heard; got != "20, then 4000 bye" {
			t.Errorf("the site heard %s", got)
		}
	}
}
