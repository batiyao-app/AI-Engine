package chatgpt

import (
	"bufio"
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/batiyao-app/AI-Engine/spec"
	"image"
	"image/color"
	"image/png"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeOpenAI stands in for auth.openai.com and api.openai.com.
type fakeOpenAI struct {
	t         *testing.T
	key       *rsa.PrivateKey
	mu        sync.Mutex
	challenge string
	nonce     string
	access    string // the valid access token
	refresh   string // the valid refresh token
	used      map[string]bool
	client    string // the client ID tokens are issued to
	issue     string // a client ID the callback issues (dynamic registration)
	hints     url.Values
	deny401   bool // the next /responses answers 401
	killGrant bool // refreshes fail with invalid_grant
	bodies    []map[string]any
	auth, api *httptest.Server
}

const clientID = "oaiapp_test123"

func newFake(t *testing.T) *fakeOpenAI {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	f := &fakeOpenAI{t: t, key: key, used: map[string]bool{}, client: clientID}
	f.auth = httptest.NewServer(http.HandlerFunc(f.authHandler))
	f.api = httptest.NewServer(http.HandlerFunc(f.apiHandler))
	oldA, oldP := AuthBase, APIBase
	AuthBase, APIBase = f.auth.URL, f.api.URL
	t.Cleanup(func() { AuthBase, APIBase = oldA, oldP; f.auth.Close(); f.api.Close() })
	return f
}

func (f *fakeOpenAI) idToken() string {
	enc := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	h := enc(map[string]any{"alg": "RS256", "kid": "k1"})
	p := enc(map[string]any{"iss": "https://auth.openai.com", "sub": "user-1", "aud": f.client, "exp": time.Now().Add(time.Hour).Unix(), "nonce": f.nonce, "email": "s@example.com"})
	sum := sha256.Sum256([]byte(h + "." + p))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
	return h + "." + p + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (f *fakeOpenAI) tokens() map[string]any {
	f.access, f.refresh = "at-"+fmt.Sprint(time.Now().UnixNano()), "rt-"+fmt.Sprint(time.Now().UnixNano())
	return map[string]any{"access_token": f.access, "refresh_token": f.refresh, "id_token": f.idToken(), "token_type": "Bearer", "expires_in": 3600,
		"scope": "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct"}
}

func (f *fakeOpenAI) authHandler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/.well-known/jwks.json":
		json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": "k1",
			"n": base64.RawURLEncoding.EncodeToString(f.key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(f.key.E)).Bytes())}}})
	case "/api/accounts/oauth/token":
		_ = r.ParseForm()
		if r.Form.Get("client_id") != f.client || r.Form.Get("resource") != "https://api.openai.com/v1" {
			w.WriteHeader(400)
			json.NewEncoder(w).Encode(map[string]any{"error": "invalid_client"})
			return
		}
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("code") != "the-code" || base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge {
				w.WriteHeader(400)
				json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant"})
				return
			}
		case "refresh_token":
			rt := r.Form.Get("refresh_token")
			if f.killGrant || f.used[rt] || rt != f.refresh {
				w.WriteHeader(400)
				json.NewEncoder(w).Encode(map[string]any{"error": "refresh_token_reused"})
				return
			}
			f.used[rt] = true
		}
		json.NewEncoder(w).Encode(f.tokens())
	case "/oauth/revoke":
		w.WriteHeader(200)
	default:
		http.NotFound(w, r)
	}
}

var forbidden = []string{"previous_response_id", "conversation", "user", "safety_identifier", "metadata", "prompt_cache_key", "prompt_cache_retention", "max_output_tokens", "tools", "background", "truncation", "temperature"}

func (f *fakeOpenAI) apiHandler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	ok := r.Header.Get("Authorization") == "Bearer "+f.access && !f.deny401
	f.deny401 = false
	f.mu.Unlock()
	if !ok {
		w.WriteHeader(401)
		json.NewEncoder(w).Encode(map[string]any{"detail": "unauthorized"})
		return
	}
	switch r.URL.Path {
	case "/models":
		json.NewEncoder(w).Encode(map[string]any{"models": []any{
			map[string]any{"slug": "gpt-test", "display_name": "GPT Test", "visibility": "list"},
			map[string]any{"slug": "hidden", "visibility": "hide"},
			map[string]any{"slug": "limit", "visibility": "list"},
			map[string]any{"slug": "wide", "visibility": "list", "context_window": 272000, "max_context_window": 400000},
			map[string]any{"slug": "small", "visibility": "list", "max_context_window": 40000, "effective_context_window_percent": 90},
		}})
	case "/responses":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.bodies = append(f.bodies, body)
		f.mu.Unlock()
		if body["model"] == "limit" {
			w.WriteHeader(429)
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "subscription_sharing_usage_limit_exceeded", "message": "limit"}})
			return
		}
		if b, _ := json.Marshal(body["input"]); strings.Contains(string(b), "too long") {
			w.WriteHeader(400)
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "context_length_exceeded", "message": "Your input exceeds the context window of this model."}})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		words := []string{"Hello", " from", " a", " fake", " model", " that", " goes", " on", " and", " on."}
		for _, d := range words {
			b, _ := json.Marshal(map[string]any{"type": "response.output_text.delta", "delta": d})
			fmt.Fprintf(w, "event: response.output_text.delta\ndata: %s\n\n", b)
		}
		fmt.Fprint(w, "event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n")
	default:
		http.NotFound(w, r)
	}
}

// browser plays the person: it reads the authorize link and returns to the
// loopback callback as OpenAI would.
func (f *fakeOpenAI) browser(link string) error {
	u, _ := url.Parse(link)
	q := u.Query()
	f.mu.Lock()
	f.hints = q
	f.mu.Unlock()
	for k, want := range map[string]string{"response_type": "code", "code_challenge_method": "S256",
		"resource": "https://api.openai.com/v1", "scope": scopes} {
		if q.Get(k) != want {
			f.t.Errorf("authorize %s = %q, want %q", k, q.Get(k), want)
		}
	}
	if !strings.HasPrefix(q.Get("ext_agent_host_id"), "urn:uuid:") {
		f.t.Errorf("no host id: %q", q.Get("ext_agent_host_id"))
	}
	f.mu.Lock()
	f.challenge, f.nonce = q.Get("code_challenge"), q.Get("nonce")
	f.mu.Unlock()
	go func() {
		v := url.Values{"code": {"the-code"}, "state": {q.Get("state")}}
		if f.issue != "" {
			v.Set("client_id", f.issue)
		}
		cb := q.Get("redirect_uri") + "?" + v.Encode()
		if resp, err := http.Get(cb); err == nil {
			resp.Body.Close()
		}
	}()
	return nil
}

func login(t *testing.T, f *fakeOpenAI, home string) *Credentials {
	f.issue = clientID
	c, err := Login(context.Background(), LoginOptions{ClientID: clientID, RedirectURI: "http://127.0.0.1:0/auth/callback", Home: home, Out: io.Discard, Open: f.browser})
	if err == nil {
		return c
	}
	t.Fatal(err)
	return nil
}

func TestLoginRefusesBadInputs(t *testing.T) {
	if err := CheckClientID("app_EMoamEEZ73f0CkXaXp7hrann"); err == nil {
		t.Error("accepted a client ID that isn't an OpenAI app's")
	}
	if err := CheckClientID(""); err == nil {
		t.Error("accepted no client ID: the engine carries none")
	}
	for _, r := range []string{"http://localhost:1455/auth/callback", "https://127.0.0.1:1455/auth/callback", "http://127.0.0.1/auth/callback", "http://127.0.0.1:1455/cb"} {
		if _, err := checkRedirect(r); err == nil {
			t.Errorf("accepted redirect %s", r)
		}
	}
}

// mcp runs the adapter as the engine would and answers one call per run.
func acct(home string) Account { return Account{Home: home, Name: DefaultName} }

func mcp(t *testing.T, home string, calls ...map[string]any) []map[string]any {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() { _ = Serve(context.Background(), acct(home), inR, outW); outW.Close() }()
	enc := json.NewEncoder(inW)
	dec := bufio.NewScanner(outR)
	dec.Buffer(make([]byte, 1<<20), 16<<20)
	var replies []map[string]any
	send := func(id int, method string, params any) map[string]any {
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		if !dec.Scan() {
			t.Fatal("no reply")
		}
		var r map[string]any
		_ = json.Unmarshal(dec.Bytes(), &r)
		return r
	}
	send(1, "initialize", map[string]any{})
	replies = append(replies, send(2, "tools/list", map[string]any{}))
	for i, c := range calls {
		replies = append(replies, send(3+i, "tools/call", c))
	}
	inW.Close()
	return replies
}

func result(r map[string]any) (text, code string) {
	res, _ := r["result"].(map[string]any)
	if sc, ok := res["structuredContent"].(map[string]any); ok {
		code, _ = sc["code"].(string)
	}
	if c, ok := res["content"].([]any); ok && len(c) > 0 {
		text, _ = c[0].(map[string]any)["text"].(string)
	}
	return
}

func TestConnectAndServeStateless(t *testing.T) {
	f := newFake(t)
	home := t.TempDir()
	c := login(t, f, home)
	if c.Subject != "user-1" || len(c.Models) != 4 || c.Models[0].Slug != "gpt-test" {
		t.Fatalf("credentials: %+v", c)
	}
	if err := Save(acct(home), c); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(acct(home).Path()); st.Mode().Perm() != 0o600 {
		t.Errorf("credentials readable by others: %v", st.Mode())
	}

	png := base64.StdEncoding.EncodeToString([]byte("\x89PNG fake"))
	pdf := base64.StdEncoding.EncodeToString([]byte("%PDF-1.7 fake"))
	txt := base64.StdEncoding.EncodeToString([]byte("plain words"))
	r := mcp(t, home,
		map[string]any{"name": "generate_gpt-test", "arguments": map[string]any{"prompt": "Say hello", "language": "hi"}},
		map[string]any{"name": "generate_gpt-test", "arguments": map[string]any{"prompt": "Again", "max_tokens": 2}},
		map[string]any{"name": "transform_gpt-test", "arguments": map[string]any{"instruction": "Describe", "files": []any{
			map[string]any{"data": png, "mime_type": "image/png", "name": "a.png"},
			map[string]any{"data": pdf, "mime_type": "application/pdf", "name": "b.pdf"},
			map[string]any{"data": txt, "mime_type": "text/plain", "name": "c.txt"}}}},
		map[string]any{"name": "generate_limit", "arguments": map[string]any{"prompt": "x"}},
	)

	// Tools: one per kind and model, labelled external:openai.
	tl := r[0]["result"].(map[string]any)["tools"].([]any)
	if len(tl) != 8 {
		t.Fatalf("%d tools, want 8 (hidden model left out)", len(tl))
	}
	for _, x := range tl {
		meta := x.(map[string]any)["_meta"].(map[string]any)
		if meta["batiyao/host"] != "external:openai" || !strings.HasPrefix(meta["batiyao/model"].(string), "openai/") {
			t.Errorf("tool meta: %v", meta)
		}
	}
	if text, code := result(r[1]); code != "" || text != "Hello from a fake model that goes on and on." {
		t.Errorf("generate: %q %q", text, code)
	}
	if text, _ := result(r[2]); len([]rune(text)) > 8 {
		t.Errorf("max_tokens 2 not kept: %q", text)
	}
	if _, code := result(r[4]); code != "UNSUPPORTED" {
		t.Errorf("usage limit = %q, want UNSUPPORTED", code)
	}

	// Every request stood alone, kept nothing at OpenAI, carried nothing
	// that links it to another.
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bodies) != 4 {
		t.Fatalf("%d requests", len(f.bodies))
	}
	for _, b := range f.bodies {
		if b["store"] != false || b["stream"] != true {
			t.Errorf("store/stream: %v", b)
		}
		for _, k := range forbidden {
			if _, ok := b[k]; ok {
				t.Errorf("request carries %s", k)
			}
		}
		in := b["input"].([]any)
		if len(in) != 1 || in[0].(map[string]any)["role"] != "user" {
			t.Errorf("input isn't one standalone message: %v", in)
		}
	}
	if !strings.Contains(f.bodies[0]["instructions"].(string), "hi") {
		t.Error("language not passed")
	}
	parts := f.bodies[2]["input"].([]any)[0].(map[string]any)["content"].([]any)
	types := []string{}
	for _, p := range parts {
		types = append(types, p.(map[string]any)["type"].(string))
	}
	if strings.Join(types, ",") != "input_text,input_image,input_file,input_text" {
		t.Errorf("transform parts: %v", types)
	}

	// Nothing but the sign-in and the host id is on disk.
	ents, _ := os.ReadDir(home)
	for _, e := range ents {
		if e.Name() != DefaultName+".json" && e.Name() != hostIDFile {
			t.Errorf("left on disk: %s", e.Name())
		}
	}
}

// Tool Spec 1.23: the window goes on where OpenAI's list has one, less what
// the model's thinking takes, and a prompt may be as long as it reads. A
// text that is too long is INVALID_INPUT, never TOO_LARGE: that is for
// files.
func TestWindow(t *testing.T) {
	f := newFake(t)
	home := t.TempDir()
	if err := Save(acct(home), login(t, f, home)); err != nil {
		t.Fatal(err)
	}
	pdf := base64.StdEncoding.EncodeToString([]byte("%PDF-1.7 fake"))
	r := mcp(t, home,
		map[string]any{"name": "generate_gpt-test", "arguments": map[string]any{"prompt": "too long"}},
		map[string]any{"name": "generate_small", "arguments": map[string]any{"prompt": "too long " + strings.Repeat("\u092c", 100000)}},
		map[string]any{"name": "transform_small", "arguments": map[string]any{"instruction": "Shorten", "text": "too long"}},
		map[string]any{"name": "transform_small", "arguments": map[string]any{"instruction": "too long", "files": []any{map[string]any{"data": pdf, "mime_type": "application/pdf", "name": "b.pdf"}}}},
	)
	s, err := spec.Load()
	if err != nil {
		t.Fatal(err)
	}
	type says struct{ window, answer, prompt int }
	// 272000 x 95% - 25000; 40000 x 90%, less a quarter.
	want := map[string]says{"gpt-test": {0, 0, 20000}, "limit": {0, 0, 20000}, "wide": {233400, 8192, 400000}, "small": {27000, 6750, 81000}}
	for _, x := range r[0]["result"].(map[string]any)["tools"].([]any) {
		b, _ := json.Marshal(x)
		var tl struct {
			InputSchema json.RawMessage
			Meta        map[string]json.RawMessage `json:"_meta"`
		}
		_ = json.Unmarshal(b, &tl)
		var kind, model string
		_ = json.Unmarshal(tl.Meta["batiyao/kind"], &kind)
		_ = json.Unmarshal(tl.Meta["batiyao/model"], &model)
		w, got := want[strings.TrimPrefix(model, "openai/")], says{}
		c, err := s.ToolContext(kind, tl.Meta[spec.ContextMeta])
		if err != nil {
			t.Errorf("%s: %v", model, err)
		}
		if c != nil {
			got.window, got.answer = c.Window, c.Answer
		}
		if err := s.CheckToolSchema(kind, tl.InputSchema); err != nil {
			t.Errorf("%s: %v", model, err)
		}
		if got.prompt = s.TextLimits(kind, tl.InputSchema)["prompt"]; kind == "text.transform" {
			got.prompt = w.prompt
		}
		if got != w {
			t.Errorf("%s %s: %+v, want %+v", kind, model, got, w)
		}
	}
	for i, w := range []struct{ code, says string }{{"INVALID_INPUT", "gpt-test reads at once"}, {"INVALID_INPUT", "about 20200 characters"}, {"INVALID_INPUT", "small reads at once"}, {"TOO_LARGE", "too large"}} {
		if text, code := result(r[i+1]); code != w.code || !strings.Contains(text, w.says) {
			t.Errorf("call %d: %s %q, want %s", i+1, code, text, w.code)
		}
	}
}

func TestRefreshAndSignOut(t *testing.T) {
	f := newFake(t)
	home := t.TempDir()
	c := login(t, f, home)
	_ = Save(acct(home), c)

	// OpenAI turns the token down once: the adapter renews it and goes on.
	f.mu.Lock()
	f.deny401 = true
	f.mu.Unlock()
	r := mcp(t, home, map[string]any{"name": "generate_gpt-test", "arguments": map[string]any{"prompt": "hi"}})
	if _, code := result(r[1]); code != "" {
		t.Fatalf("after a refused token: %q", code)
	}
	c2, _ := Load(acct(home))
	if c2.RefreshToken == c.RefreshToken || c2.AccessToken == c.AccessToken {
		t.Error("tokens not rotated and saved")
	}

	// The sign-in can no longer be refreshed: signed out, UNSUPPORTED.
	f.mu.Lock()
	f.deny401, f.killGrant = true, true
	f.mu.Unlock()
	r = mcp(t, home, map[string]any{"name": "generate_gpt-test", "arguments": map[string]any{"prompt": "hi"}})
	if _, code := result(r[1]); code != "UNSUPPORTED" {
		t.Errorf("expired sign-in = %q, want UNSUPPORTED", code)
	}
	if !SignedOut(acct(home)) {
		t.Error("not marked signed out")
	}
}

func TestImportKeepsThisHost(t *testing.T) {
	f := newFake(t)
	laptop, vm := t.TempDir(), t.TempDir()
	c := login(t, f, laptop)
	_ = Save(acct(laptop), c)
	vmID, _ := HostID(vm)
	got, err := Import(context.Background(), acct(laptop).Path(), clientID)
	if err != nil {
		t.Fatal(err)
	}
	if got.RefreshToken == c.RefreshToken {
		t.Error("imported sign-in not refreshed here")
	}
	if id, _ := HostID(vm); id != vmID {
		t.Error("the VM's host id changed")
	}
	laptopID, _ := HostID(laptop)
	if laptopID == vmID {
		t.Error("two machines share a host id")
	}
	if _, err := Import(context.Background(), acct(laptop).Path(), "oaiapp_other"); err == nil {
		t.Error("imported a sign-in made with another client ID")
	}
}

// Without --client-id, OpenAI registers the engine on first sign-in and
// issues the supplier's own client ID; signing in again reuses it.
func TestSignInWithoutClientID(t *testing.T) {
	f := newFake(t)
	home := t.TempDir()
	f.client, f.issue = "oaiapp_issued42", "oaiapp_issued42"
	c, err := Login(context.Background(), LoginOptions{Home: home, Out: io.Discard, Open: f.browser})
	if err != nil {
		t.Fatal(err)
	}
	if c.ClientID != "oaiapp_issued42" || c.Registered || c.RedirectURI != "" {
		t.Fatalf("credentials: %+v", c)
	}
	f.mu.Lock()
	h := f.hints
	f.mu.Unlock()
	if h.Get("client_id") != "dynamic_agent_client" || h.Get("agent_name_hint") != "Batiyao AI Engine" {
		t.Errorf("first sign-in: client_id %q, agent_name_hint %q", h.Get("client_id"), h.Get("agent_name_hint"))
	}
	if !strings.HasPrefix(h.Get("redirect_uri"), "http://127.0.0.1:") || strings.HasSuffix(h.Get("redirect_uri"), ":0/auth/callback") {
		t.Errorf("callback isn't a real free port: %s", h.Get("redirect_uri"))
	}

	// Again, on the same account: the issued ID, no new registration.
	f.issue = ""
	if _, err := Login(context.Background(), LoginOptions{Issued: c.ClientID, Home: home, Out: io.Discard, Open: f.browser}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	h = f.hints
	f.mu.Unlock()
	if h.Get("client_id") != "oaiapp_issued42" || h.Has("agent_name_hint") || h.Has("id_token_hint") {
		t.Errorf("re-sign-in: %v", h)
	}

	// A registration OpenAI didn't finish (no client ID issued) is refused.
	if _, err := Login(context.Background(), LoginOptions{Home: home, Out: io.Discard, Open: f.browser}); err == nil {
		t.Error("accepted a sign-in with no issued client ID")
	}
	// --redirect-uri is only for a registered app.
	if _, err := Login(context.Background(), LoginOptions{RedirectURI: DefaultRedirectURI, Home: home, Out: io.Discard}); err == nil {
		t.Error("accepted --redirect-uri without --client-id")
	}
}

func TestAccountNames(t *testing.T) {
	for label, want := range map[string]string{"": "chatgpt", "work": "chatgpt-work"} {
		if got, err := AccountName(label); err != nil || got != want {
			t.Errorf("AccountName(%q) = %q %v", label, got, err)
		}
	}
	if _, err := AccountName("Work Account"); err == nil {
		t.Error("accepted a label with spaces")
	}
	if !IsAccountName("chatgpt-work") || IsAccountName("chatgptwork") || IsAccountName("other") {
		t.Error("IsAccountName")
	}
}

// --device-code: a code on any device, then ChatGPT's Codex endpoint, with
// the same stateless request.
func TestDeviceCode(t *testing.T) {
	enc := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	jwt := func(acct string) string {
		return enc(map[string]any{"alg": "none"}) + "." + enc(map[string]any{accountClaim: map[string]any{"chatgpt_account_id": acct}, "email": "d@example.com"}) + ".sig"
	}
	var mu sync.Mutex
	polls, rejectFirst := 0, false
	var bodies []map[string]any
	var hdrs []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/accounts/deviceauth/usercode":
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			if b["client_id"] != codexClientID {
				w.WriteHeader(400)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"device_auth_id": "da1", "user_code": "ABCD-1234", "interval": "1"})
		case "/api/accounts/deviceauth/token":
			if polls++; polls < 2 {
				w.WriteHeader(403) // not entered yet
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"authorization_code": "ac", "code_verifier": "cv"})
		case "/oauth/token":
			_ = r.ParseForm()
			if r.Form.Get("client_id") != codexClientID || (r.Form.Get("grant_type") == "authorization_code" && (r.Form.Get("code") != "ac" || r.Form.Get("redirect_uri") != deviceCallback)) {
				w.WriteHeader(400)
				json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"access_token": jwt("acc-1"), "refresh_token": "r", "id_token": jwt("acc-1"), "expires_in": 3600})
		case "/codex/models":
			if r.Header.Get("chatgpt-account-id") != "acc-1" {
				w.WriteHeader(401)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"models": []any{map[string]any{"slug": "gpt-codex-test", "visibility": "list"}, map[string]any{"slug": "gpt-codex-two", "visibility": "list"}}})
		case "/codex/responses":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			bodies, hdrs = append(bodies, b), append(hdrs, r.Header.Clone())
			w.Header().Set("Content-Type", "text/event-stream")
			if tl, _ := b["tools"].([]any); len(tl) == 1 {
				if b["model"] == "gpt-codex-test" && rejectFirst {
					w.WriteHeader(400)
					json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "invalid_request_error", "message": "The 'gpt-codex-test' model is not supported when using Codex with a ChatGPT account."}})
					return
				}
				made := tinyPNG()
				if tl[0].(map[string]any)["size"] != "auto" {
					made = framedPNG(48, 32) // as a plan did: 1536 by 1024 whatever size was asked
				}
				item, _ := json.Marshal(map[string]any{"type": "response.output_item.done", "item": map[string]any{"type": "image_generation_call", "result": base64.StdEncoding.EncodeToString(made)}})
				fmt.Fprintf(w, "data: %s\n\ndata: {\"type\":\"response.completed\"}\n\n", item)
				return
			}
			fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\ndata: {\"type\":\"response.completed\"}\n\n")
		}
	}))
	defer srv.Close()
	oldA, oldC := AuthBase, CodexBase
	AuthBase, CodexBase = srv.URL, srv.URL+"/codex"
	defer func() { AuthBase, CodexBase = oldA, oldC }()

	var out strings.Builder
	c, err := DeviceLogin(context.Background(), &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "ABCD-1234") || !strings.Contains(out.String(), "auth.openai.com/codex/device") {
		t.Errorf("code not shown: %s", out.String())
	}
	if c.Route != RouteDevice || c.AccountID != "acc-1" || len(c.Models) != 2 || c.Email != "d@example.com" {
		t.Fatalf("credentials: %+v", c)
	}
	home := t.TempDir()
	if _, err := Renew(context.Background(), acct(home)); err == nil {
		t.Error("renewed an account that isn't connected")
	}
	c.Models = c.Models[:1] // as if signed in before the plan had the second model
	_ = Save(acct(home), c)
	// --refresh: the saved sign-in, the plan's models asked for again.
	if rc, err := Renew(context.Background(), acct(home)); err != nil || len(rc.Models) != 2 || rc.Route != RouteDevice || rc.AccountID != "acc-1" {
		t.Fatalf("renew: %+v %v", rc, err)
	} else {
		c = rc
		_ = Save(acct(home), c)
	}
	r := mcp(t, home,
		map[string]any{"name": "generate_gpt-codex-test", "arguments": map[string]any{"prompt": "a"}},
		map[string]any{"name": "generate_gpt-codex-test", "arguments": map[string]any{"prompt": "b"}})
	for i := 1; i <= 2; i++ {
		if text, code := result(r[i]); text != "ok" || code != "" {
			t.Errorf("call %d: %q %q", i, text, code)
		}
	}
	// Pictures: offered on this route, each its own standalone request.
	names := map[string]bool{}
	for _, tl := range r[0]["result"].(map[string]any)["tools"].([]any) {
		names[tl.(map[string]any)["name"].(string)] = true
	}
	if !names["generate_image_gpt-image-2"] || !names["edit_image_gpt-image-2"] {
		t.Fatalf("image tools not offered: %v", names)
	}
	mu.Lock()
	rejectFirst = true // the plan's first model can't carry pictures: the next one does
	mu.Unlock()
	pic := base64.StdEncoding.EncodeToString([]byte("\x89PNG in"))
	ri := mcp(t, home,
		map[string]any{"name": "generate_image_gpt-image-2", "arguments": map[string]any{"prompt": "a cat", "aspect_ratio": "16:9", "count": 2}},
		map[string]any{"name": "edit_image_gpt-image-2", "arguments": map[string]any{"prompt": "make it blue", "images": []any{map[string]any{"data": pic, "mime_type": "image/png"}}}},
		map[string]any{"name": "generate_image_gpt-image-2", "arguments": map[string]any{"prompt": "a cat", "aspect_ratio": "3:2"}})
	for i, want := range []int{2, 1} {
		res, _ := ri[i+1]["result"].(map[string]any)
		content, _ := res["content"].([]any)
		if len(content) != want {
			t.Fatalf("picture call %d: %v", i+1, ri[i+1])
		}
		for _, c := range content {
			if c.(map[string]any)["type"] != "image" || c.(map[string]any)["mimeType"] != "image/png" {
				t.Errorf("not a png: %v", c)
			}
		}
	}
	// The 16:9 pictures came back 3:2: each is cut to 16:9.
	for _, c := range ri[1]["result"].(map[string]any)["content"].([]any) {
		if w, h := pngSize(t, c.(map[string]any)["data"].(string)); w != 48 || h != 27 {
			t.Errorf("a 16:9 picture is %d by %d", w, h)
		}
	}
	if _, code := result(ri[3]); code != "INVALID_INPUT" {
		t.Errorf("bad aspect ratio: %q", code)
	}
	// What it doesn't do is UNSUPPORTED, never silently ignored.
	ru := mcp(t, home,
		map[string]any{"name": "edit_image_gpt-image-2", "arguments": map[string]any{"prompt": "x", "operation": "upscale", "images": []any{map[string]any{"data": pic, "mime_type": "image/png"}}}},
		map[string]any{"name": "edit_image_gpt-image-2", "arguments": map[string]any{"prompt": "x", "strength": 0.9, "images": []any{map[string]any{"data": pic, "mime_type": "image/png"}}}})
	for i := 1; i <= 2; i++ {
		if _, code := result(ru[i]); code != "UNSUPPORTED" {
			t.Errorf("call %d: %q", i, code)
		}
	}
	// Batiyao's own sample calls pass its output checks.
	sp, _ := spec.Load()
	for _, k := range []string{"image.generate", "image.edit"} {
		args, err := sp.SampleArguments(k)
		if err != nil {
			t.Fatal(err)
		}
		name := map[string]string{"image.generate": "generate_image_gpt-image-2", "image.edit": "edit_image_gpt-image-2"}[k]
		rs := mcp(t, home, map[string]any{"name": name, "arguments": json.RawMessage(args)})
		raw, _ := json.Marshal(rs[1]["result"])
		res, files, err := spec.FromMCP(k, "openai/gpt-image-2", raw)
		if err != nil {
			t.Fatalf("%s sample: %v", k, err)
		}
		if err := sp.CheckOutput(k, res, files, args); err != nil {
			t.Errorf("%s sample fails Batiyao's check: %v", k, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	var imageCalls int
	for _, b := range bodies {
		tl, _ := b["tools"].([]any)
		if len(tl) != 1 {
			continue
		}
		imageCalls++
		tool := tl[0].(map[string]any)
		if tool["type"] != "image_generation" || tool["model"] != "gpt-image-2" {
			t.Errorf("image tool: %v", tool)
		}
		// The shape is asked in words too, for a new picture only.
		words := b["input"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
		if (tool["size"] != "auto") != strings.Contains(words, "\nShape: ") {
			t.Errorf("size %v, prompt %q", tool["size"], words)
		}
	}
	if imageCalls != 1+2+1+1+3+2 { // + the samples (generate asks for 2), each turned down once // one turned down, two pictures, the edit (on the second model)
		t.Errorf("%d picture requests", imageCalls)
	}
	for i, b := range bodies {
		if b["store"] != false {
			t.Error("store not false")
		}
		for _, k := range []string{"previous_response_id", "conversation", "prompt_cache_key", "user", "metadata"} {
			if _, ok := b[k]; ok {
				t.Errorf("request carries %s", k)
			}
		}
		for _, h := range []string{"session_id", "x-client-request-id", "conversation_id"} {
			if hdrs[i].Get(h) != "" {
				t.Errorf("request carries the %s header", h)
			}
		}
		if hdrs[i].Get("chatgpt-account-id") != "acc-1" {
			t.Error("no account header")
		}
	}
	if _, err := Import(context.Background(), acct(home).Path(), ""); err == nil {
		t.Error("imported a --device-code sign-in")
	}
}

// Sign in with ChatGPT doesn't allow image generation: text tools only.
func TestNoPicturesOnSignInWithChatGPT(t *testing.T) {
	ms := []Model{{Slug: "gpt-x"}}
	for _, tl := range tools(&Credentials{Models: ms}) {
		if strings.HasPrefix(tl.Kind, "image.") {
			t.Errorf("offered %s", tl.Name)
		}
	}
	if n := len(tools(&Credentials{Route: RouteDevice, Models: ms})); n != 4 {
		t.Errorf("--device-code offers %d tools, want 4", n)
	}
}

// framedPNG is a w by h picture whose middle is blue and whose sides (or
// top and bottom) beyond the middle square are red.
func framedPNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	side := min(w, h)
	for y := range h {
		for x := range w {
			c := color.RGBA{0, 0, 255, 255}
			if x < (w-side)/2 || x >= (w+side)/2 || y < (h-side)/2 || y >= (h+side)/2 {
				c = color.RGBA{255, 0, 0, 255}
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func pngSize(t *testing.T, data string) (int, int) {
	t.Helper()
	raw, _ := base64.StdEncoding.DecodeString(data)
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Width, cfg.Height
}

// A picture that came back another shape than asked keeps its middle, cut
// to that shape; the right shape, or what isn't a PNG, goes back as it came.
func TestFitShape(t *testing.T) {
	wide := base64.StdEncoding.EncodeToString(framedPNG(48, 32))
	for aspect, want := range map[string][2]int{"1:1": {32, 32}, "16:9": {48, 27}, "9:16": {18, 32}, "4:5": {26, 32}} {
		got := fitShape(wide, aspect)
		if w, h := pngSize(t, got); w != want[0] || h != want[1] {
			t.Errorf("%s: %d by %d, want %v", aspect, w, h, want)
		}
	}
	// The square cut is the middle: no red is left.
	raw, _ := base64.StdEncoding.DecodeString(fitShape(wide, "1:1"))
	img, _ := png.Decode(bytes.NewReader(raw))
	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			if r, _, _, _ := img.At(x, y).RGBA(); r != 0 {
				t.Fatalf("the cut kept an edge at %d,%d", x, y)
			}
		}
	}
	tall := base64.StdEncoding.EncodeToString(framedPNG(32, 48))
	if w, h := pngSize(t, fitShape(tall, "1:1")); w != 32 || h != 32 {
		t.Errorf("tall to square: %d by %d", w, h)
	}
	square := base64.StdEncoding.EncodeToString(framedPNG(32, 32))
	for _, same := range []struct{ data, aspect string }{{square, "1:1"}, {"bm90IGEgcGljdHVyZQ==", "1:1"}, {wide, ""}, {"%%", "1:1"}} {
		if fitShape(same.data, same.aspect) != same.data {
			t.Errorf("changed %q for %q", same.data[:min(8, len(same.data))], same.aspect)
		}
	}
	// The prompt asks for the shape in words.
	body, _ := imageRequest(tool{Kind: "image.generate"}, args{Prompt: "a kite", AspectRatio: "9:16"}, "m")
	words := body["input"].([]any)[0].(map[string]any)["content"].([]map[string]any)[0]["text"]
	if words != "a kite\nShape: tall (9:16)." {
		t.Errorf("prompt %q", words)
	}
}

func tinyPNG() []byte {
	var b bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// OpenAI's "turn device code sign-in on" answer reaches the supplier, with
// where to do it and the engine's own command.
func TestDeviceCodeSwitchedOff(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		fmt.Fprint(w, `{"error":{"message":"Enable device code sign-in for Codex, Excel, PowerPoint, and Word in ChatGPT Security Settings, then run \"codex login --device-auth\" again."}}`)
	}))
	defer srv.Close()
	old := AuthBase
	AuthBase = srv.URL
	defer func() { AuthBase = old }()
	_, err := DeviceLogin(context.Background(), io.Discard)
	if err == nil || !strings.Contains(err.Error(), SecuritySettings) || !strings.Contains(err.Error(), "batiyao-engine add chatgpt --device-code") || strings.Contains(err.Error(), "codex login") {
		t.Errorf("%v", err)
	}
}

// A call bigger than the old 320 MB limit still reaches the adapter: the
// standard allows 100 MB per file with no total per call.
func TestLargeCall(t *testing.T) {
	if testing.Short() {
		t.Skip("sends a 400 MB call")
	}
	if avail := availableMemory(); avail > 0 && avail < 3<<30 {
		t.Skipf("sends a 400 MB call, which needs about 2.3 GB; %d MB is free", avail>>20)
	}
	f := newFake(t)
	home := t.TempDir()
	if err := Save(acct(home), login(t, f, home)); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("A", 400<<20)
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"no-such-tool","arguments":{"pad":"` + big + `"}}}` + "\n"
	var out bytes.Buffer
	if err := Serve(context.Background(), acct(home), strings.NewReader(in), &out); err != nil {
		t.Fatalf("serve: %v", err)
	}
	if !strings.Contains(out.String(), `"id":1`) || !strings.Contains(out.String(), "no tool no-such-tool") {
		t.Fatalf("no answer to the large call: %.300s", out.String())
	}
}

// availableMemory is the memory free for new work on Linux (MemAvailable),
// or 0 where it isn't known.
func availableMemory() int64 {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "MemAvailable:" {
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			return kb << 10
		}
	}
	return 0
}
