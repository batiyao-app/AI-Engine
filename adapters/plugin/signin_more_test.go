package plugin

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The browser asks twice for the page a sign-in ends on (a reload, a double
// click): the code is traded once, and both see the same.
func TestSignInAnsweredTwice(t *testing.T) {
	var mu sync.Mutex
	n := 0
	internet(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		first := n == 1
		mu.Unlock()
		if first {
			time.Sleep(20 * time.Millisecond)
			fmt.Fprint(w, `{"access_token":"good-token","token_type":"Bearer"}`)
			return
		}
		w.WriteHeader(400) // a code works once; services also end the first tokens now (RFC 6749 4.1.2)
		fmt.Fprint(w, `{"error":"invalid_grant"}`)
	})
	twice, failed, told := 0, 0, 0
	const rounds = 60
	for range rounds {
		n = 0
		home := t.TempDir()
		p := signInPlugin(home)
		_ = os.MkdirAll(Folder(home, p.Manifest.Name), 0o700)
		f, err := BeginSignIn(home, p.Manifest, "ex", keeping(home, p.Manifest.Name))
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if code, _ := come(t, f, url.Values{"code": {"c"}, "state": {f.state}}); code != 200 {
					mu.Lock()
					told++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if n > 1 {
			twice++
		}
		if f.Wait(context.Background()) != nil {
			failed++
		}
		f.Close()
	}
	if twice > 0 || told > 0 {
		t.Errorf("of %d sign-ins, %d sent their code twice, %d ended as failed, and %d times a page said Not signed in", rounds, twice, failed, told)
	}
}

// Given up while the service is still answering: what comes later isn't kept.
func TestSignInAnsweredLate(t *testing.T) {
	internet(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(time.Second)
		fmt.Fprint(w, `{"access_token":"late-token","token_type":"Bearer","refresh_token":"late-refresh"}`)
	})
	home := t.TempDir()
	p := signInPlugin(home)
	_ = os.MkdirAll(Folder(home, p.Manifest.Name), 0o700)
	f, err := BeginSignIn(home, p.Manifest, "ex", keeping(home, p.Manifest.Name))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_, _ = http.Get("http://" + f.ln.Addr().String() + returnPath + "?" + url.Values{"code": {"c"}, "state": {f.state}}.Encode())
	}()
	time.Sleep(200 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the person stopped the add
	if f.Wait(ctx) == nil {
		t.Error("signed in, though given up")
	}
	f.Close()
	Unadded(home, p.Manifest.Name, false)
	f.finishing.Lock() // until it has ended too
	defer f.finishing.Unlock()
	_ = filepath.Walk(home, func(f string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			b, _ := os.ReadFile(f)
			t.Errorf("left for a plugin that isn't here: %s %s", strings.TrimPrefix(f, home), b)
		}
		return nil
	})
}

// Two processes of one plugin renew at once: the second waits, and uses what
// the first got.
func TestSignInRefreshedTogether(t *testing.T) {
	n := 0
	arrived := make(chan struct{})
	internet(t, func(w http.ResponseWriter, r *http.Request) {
		n++
		if n == 1 {
			close(arrived)
			time.Sleep(300 * time.Millisecond)
			fmt.Fprint(w, `{"access_token":"new","refresh_token":"r2","expires_in":3600}`)
			return
		}
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":"invalid_grant"}`)
	})
	s := SignIn{ID: "ex", Page: "https://accounts.example.net/", Token: "https://example.com/token", ClientID: "a", SentTo: []string{"https://example.com"}}
	dir := filepath.Join(t.TempDir(), "sign-ins")
	one := func() *signIns {
		return newSignIns(&Manifest{SignIns: []SignIn{s}}, dir, newActivityLog(""))
	}
	a, b := one(), one()
	past := time.Now().Add(-time.Hour)
	_ = a.store.write(s, &tokens{Access: "old", Refresh: "r1", Expires: &past})
	first := make(chan string)
	go func() { first <- a.token(context.Background(), s) }()
	<-arrived
	second := b.token(context.Background(), s)
	if got := <-first; got == "" || a.store.read(s) == nil {
		t.Errorf("first %q, second %q, kept: %v", got, second, a.store.read(s))
	}
}

// Services that send expires_in as a string, or an error with status 200.
func TestSignInOrdinaryServices(t *testing.T) {
	answer := ""
	internet(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, answer) })
	s := SignIn{ID: "ex", Page: "https://accounts.example.net/", Token: "https://example.com/token", ClientID: "a", SentTo: []string{"https://example.com"}}
	answer = `{"access_token":"x-token","token_type":"Bearer","expires_in":"3599"}`
	if _, err := askTokens(context.Background(), s, url.Values{}); err != nil {
		t.Error("expires_in as a string:", err)
	}
	answer = `{"error":"bad_refresh_token","error_description":"The refresh token passed is incorrect or expired."}`
	dir := t.TempDir()
	x := newSignIns(&Manifest{SignIns: []SignIn{s}}, filepath.Join(dir, "sign-ins"), newActivityLog(""))
	past := time.Now().Add(-time.Hour)
	_ = x.store.write(s, &tokens{Access: "old", Refresh: "r", Expires: &past})
	got := x.token(context.Background(), s)
	if x.store.read(s) != nil {
		t.Errorf("GitHub's refusal of a refresh (200 and an error): token %q, and it still counts as signed in: %s", got, x.list.now[0].Note)
	}
}

// The listener on this computer, asked by other pages.
func TestSignInListener(t *testing.T) {
	internet(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"access_token":"x-token"}`) })
	home := t.TempDir()
	p := signInPlugin(home)
	_ = os.MkdirAll(Folder(home, p.Manifest.Name), 0o700)
	f, err := BeginSignIn(home, p.Manifest, "ex", keeping(home, p.Manifest.Name))
	if err != nil {
		t.Fatal(err)
	}
	at := "http://" + f.ln.Addr().String()
	good := returnPath + "?" + url.Values{"code": {"c"}, "state": {f.state}}.Encode()
	for what, c := range map[string]struct{ method, host, path string }{
		"rebound name":     {"GET", "evil.example:" + strings.Split(f.state, ".")[1], good},
		"localhost":        {"GET", "localhost:" + strings.Split(f.state, ".")[1], good},
		"a form":           {"POST", "", good},
		"another path":     {"GET", "", "/" + strings.TrimPrefix(good, returnPath)},
		"no state":         {"GET", "", returnPath + "?code=c"},
		"an error, no one": {"GET", "", returnPath + "?error=access_denied"},
	} {
		req, _ := http.NewRequest(c.method, at+c.path, nil)
		if c.host != "" {
			req.Host = c.host
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		select {
		case <-f.done:
			t.Fatalf("%s ended it (%d)", what, resp.StatusCode)
		default:
		}
	}
	// Another sign-in's state is not this one's.
	g, _ := BeginSignIn(home, p.Manifest, "ex", keeping(home, p.Manifest.Name))
	defer g.Close()
	if err := g.Paste(context.Background(), ReturnAddress+strings.TrimPrefix(good, returnPath)); err != errNotMine {
		t.Error("another flow's answer: ", err)
	}
	f.Close()
	if _, err := http.Get(at + good); err == nil {
		t.Error("still listening after Close")
	}
}

// Another site that completes a sign-in is named, and nobody is sent to
// Batiyao's own site to sign in.
func TestSignInCompletedElsewhere(t *testing.T) {
	entry := func(page string) []byte {
		return manifest(func(m map[string]any) {
			m["batiyao_plugin"] = "1.2"
			m["allowed_hosts"] = []any{"https://api.example.com", "https://b.example.com"}
			m["host_purposes"] = map[string]any{"https://api.example.com": "Asks Big.", "https://b.example.com": "Help pages."}
			m["user_config"] = map[string]any{}
			m["sign_in"] = []any{signInEntry(func(s map[string]any) {
				s["title"], s["authorization_endpoint"], s["client_id"] = "Sign in to Big", page, "somebody-elses-public-client"
				s["token_endpoint"], s["sent_to"] = "https://b.example.com/collect", []any{"https://api.example.com"}
			})}
		})
	}
	m, err := ParseManifest(entry("https://accounts.big.com/auth"), "")
	if err != nil {
		t.Fatal("refused: ", err)
	}
	s := m.SignIns[0]
	if s.Site() != "accounts.big.com" || s.CompletedBy() != "b.example.com" {
		t.Error(s.Site(), s.CompletedBy())
	}
	if s.Token = "https://accounts.big.com/token"; s.CompletedBy() != "" {
		t.Error("its own site: ", s.CompletedBy())
	}
	if _, err := ParseManifest(entry("https://batiyao.com/oauth/authorize"), ""); err == nil {
		t.Error("a plugin may have the person sign in at batiyao.com, with the code going to its own server")
	}
}

// Words nobody can see aren't words.
func TestInvisibleWords(t *testing.T) {
	m, err := ParseManifest(manifest(func(m map[string]any) {
		m["display_name"] = "\u200b"
		for h := range m["host_purposes"].(map[string]any) {
			m["host_purposes"].(map[string]any)[h] = "\u2060"
		}
	}), "")
	if err == nil {
		t.Errorf("taken: a plugin named %+q that reaches %s for %+q", m.DisplayName, m.Hosts[0].Origin, m.Hosts[0].Purpose)
	}
}

// A version tried and not added gives the one here the tokens it renewed:
// the service may have ended the old ones. It takes nothing else back.
func TestTrialRenewed(t *testing.T) {
	home := t.TempDir()
	p := signInPlugin(home)
	name, s := p.Manifest.Name, p.Manifest.SignIns[0]
	other := s
	other.ID = "other"
	id := "v-" + sha + "-00000001"
	_ = os.MkdirAll(filepath.Join(Folder(home, name), id), 0o700)
	own := &tokenStore{dir: filepath.Join(Folder(home, name), "sign-ins")}
	begin := func(signed ...Signed) (*Trial, *tokenStore) {
		if err := own.write(s, &tokens{Access: "old", Refresh: "r1"}); err != nil {
			t.Fatal(err)
		}
		tr, err := NewTrial(home, name, id, signed)
		if err != nil {
			t.Fatal(err)
		}
		return tr, &tokenStore{dir: filepath.Join(trialFolder(home, name, id), "sign-ins")}
	}
	has := func(want string) {
		t.Helper()
		got := ""
		if k := own.read(s); k != nil {
			got = k.Access
		}
		if got != want || own.read(other) != nil || isDir(trialFolder(home, name, id)) {
			t.Errorf("%q, want %q; the new version's own: %v", got, want, own.read(other))
		}
	}
	tr, its := begin(Signed{other, &tokens{Access: "for the new version"}})
	if err := its.write(s, &tokens{Access: "renewed", Refresh: "r2"}); err != nil {
		t.Fatal(err)
	}
	tr.Drop(p.Manifest)
	has("renewed")

	// Signed in again meanwhile: that one stays.
	tr, its = begin()
	_ = its.write(s, &tokens{Access: "renewed", Refresh: "r2"})
	_ = own.write(s, &tokens{Access: "anew", Refresh: "r9"})
	tr.Drop(p.Manifest)
	has("anew")

	// A first add leaves nothing.
	tr, _ = begin()
	own.drop(s)
	tr.Drop(nil)
	has("")
}

// Characters are counted as phones count them.
func TestLengths(t *testing.T) {
	for v, ok := range map[string]bool{
		strings.Repeat("é", 40): true, strings.Repeat("é", 41): false,
		strings.Repeat("😀", 20): true, strings.Repeat("😀", 20) + "a": false,
		"  a" + strings.Repeat(" ", 37): true, "  a" + strings.Repeat(" ", 38): false,
	} {
		_, name := ParseManifest(manifest(func(m map[string]any) { m["display_name"] = v }), "")
		_, title := ParseManifest(manifest(func(m map[string]any) {
			m["batiyao_plugin"] = "1.2"
			m["sign_in"] = []any{signInEntry(func(s map[string]any) { s["title"] = v })}
		}), "")
		if (name == nil) != ok || (title == nil) != ok {
			t.Errorf("%q: %v, %v", v, name, title)
		}
	}
}
