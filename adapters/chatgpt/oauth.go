package chatgpt

import (
	"bufio"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var httpClient = &http.Client{Timeout: 30 * time.Second}

// dynamicClient is OpenAI's public entry point for its open-source flow: it
// registers the app for the person and issues their own client ID. It is
// never kept or used for tokens.
const dynamicClient = "dynamic_agent_client"

// AgentName is how OpenAI's consent screen names the engine.
const AgentName = "Batiyao AI Engine"

// DefaultRedirectURI is the loopback callback used unless the supplier's
// OpenAI app registered another (it must be registered with the app).
const DefaultRedirectURI = "http://127.0.0.1:1455/auth/callback"

var clientIDPattern = func(s string) bool {
	if !strings.HasPrefix(s, "oaiapp_") || len(s) <= len("oaiapp_") || len(s) > 200 {
		return false
	}
	for _, r := range s[len("oaiapp_"):] {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// LoginOptions configure Login.
type LoginOptions struct {
	// ClientID is the supplier's registered OpenAI app (oaiapp_...). Empty:
	// OpenAI registers the engine on first sign-in and issues the
	// supplier's own client ID (its open-source flow).
	ClientID string
	// Issued is the client ID OpenAI issued this account before, for
	// signing in again without registering anew.
	Issued string
	// RedirectURI is registered with the supplier's app (with ClientID
	// only); otherwise any free port on 127.0.0.1 is used.
	RedirectURI string
	Home        string // the engine's home, for the host id
	Out         io.Writer
	// Pasted, when set, is read for the final redirect URL, for a machine
	// whose browser is elsewhere: open the link on any device, then paste
	// the address it lands on.
	Pasted io.Reader
	Open   func(url string) error // opens a browser, when there is one
}

// CheckClientID says whether s looks like an OpenAI app client ID.
func CheckClientID(s string) error {
	if !clientIDPattern(s) {
		return fmt.Errorf("--client-id must be your OpenAI app's client ID (oaiapp_...), from OAuth apps in your OpenAI Platform dashboard")
	}
	return nil
}

// checkRedirect accepts only an http loopback callback on 127.0.0.1 at
// /auth/callback, as OpenAI requires for apps on the user's machine.
func checkRedirect(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Path != "/auth/callback" {
		return nil, fmt.Errorf("--redirect-uri must be http://127.0.0.1:<port>/auth/callback, registered with your OpenAI app")
	}
	return u, nil
}

func randomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Login runs Sign in with ChatGPT (authorization code with PKCE and OpenID
// Connect) and returns the supplier's credentials, with the models their
// plan offers.
func Login(ctx context.Context, o LoginOptions) (*Credentials, error) {
	registered := o.ClientID != ""
	authClient := o.ClientID // the client_id sent to authorize
	switch {
	case registered:
		if err := CheckClientID(o.ClientID); err != nil {
			return nil, err
		}
		if o.RedirectURI == "" {
			o.RedirectURI = DefaultRedirectURI
		}
	case o.RedirectURI != "":
		return nil, errors.New("--redirect-uri is only for an app you registered with OpenAI (--client-id)")
	default:
		o.RedirectURI = "http://127.0.0.1:0/auth/callback" // any free port
		authClient = dynamicClient
		if o.Issued != "" {
			if err := CheckClientID(o.Issued); err != nil {
				return nil, err
			}
			authClient = o.Issued // sign in again with the ID OpenAI issued
		}
	}
	ru, err := checkRedirect(o.RedirectURI)
	if err != nil {
		return nil, err
	}
	hostID, err := HostID(o.Home)
	if err != nil {
		return nil, err
	}
	verifier, state, nonce := randomString(48), randomString(24), randomString(24)
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {authClient},
		"redirect_uri":          {o.RedirectURI},
		"scope":                 {scopes},
		"resource":              {resource},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
		"ext_agent_host_id":     {hostID},
	}
	if authClient == dynamicClient {
		q.Set("agent_name_hint", AgentName) // first registration only
	}
	// The callback listener starts before the browser opens.
	got := make(chan url.Values, 2)
	ln, err := net.Listen("tcp", ru.Host)
	if err != nil {
		return nil, fmt.Errorf("can't listen on %s for the sign-in callback: %w", ru.Host, err)
	}
	if ru.Port() == "0" { // any free port
		ru.Host = ln.Addr().String()
		o.RedirectURI = ru.String()
		q.Set("redirect_uri", o.RedirectURI)
	}
	authURL := AuthBase + "/api/accounts/authorize?" + q.Encode()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != ru.Path {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, "Signed in to ChatGPT for the Batiyao AI Engine. You can close this tab.")
		got <- r.URL.Query()
	})}
	go srv.Serve(ln)
	defer srv.Close()

	fmt.Fprintf(o.Out, "\nSign in with ChatGPT:\n\n  %s\n\n", authURL)
	if o.Open != nil && o.Open(authURL) == nil {
		fmt.Fprintln(o.Out, "Your browser should open. Waiting for you to sign in...")
	}
	if o.Pasted != nil {
		port := ru.Port()
		fmt.Fprintln(o.Out, "No browser on this machine? Either:")
		fmt.Fprintf(o.Out, "  - forward the port from your computer, then open the link there:  ssh -N -L %s:127.0.0.1:%s <this machine>\n", port, port)
		fmt.Fprintln(o.Out, "  - or open the link on any device, sign in, and paste here the address the page lands on (it starts with "+o.RedirectURI+"):")
		go func() {
			sc := bufio.NewScanner(o.Pasted)
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if u, err := url.Parse(line); err == nil && strings.HasPrefix(line, "http") && u.Query().Get("state") != "" {
					got <- u.Query()
					return
				}
				if line != "" {
					fmt.Fprintln(o.Out, "That isn't the address the sign-in page landed on; paste the whole address.")
				}
			}
		}()
	}

	var cb url.Values
	select {
	case cb = <-got:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(15 * time.Minute):
		return nil, errors.New("sign-in timed out")
	}
	if cb.Get("state") != state {
		return nil, errors.New("the sign-in answer didn't match this attempt (state); try again")
	}
	if e := cb.Get("error"); e != "" {
		if e == "access_denied" {
			return nil, errors.New("sign-in was declined")
		}
		return nil, fmt.Errorf("sign-in failed: %s %s", e, cb.Get("error_description"))
	}
	issued := cb.Get("client_id")
	if len(cb["client_id"]) > 1 {
		return nil, errors.New("the sign-in answer was malformed (client_id twice)")
	}
	clientID := authClient
	switch {
	case authClient == dynamicClient:
		// First registration: OpenAI issues the supplier's own client ID.
		if CheckClientID(issued) != nil {
			return nil, errors.New("OpenAI didn't complete registering the engine (no client ID issued); try again")
		}
		clientID = issued
	case issued != "" && issued != authClient:
		return nil, errors.New("the sign-in answered for a different OpenAI app; check --client-id")
	}
	if cb.Get("code") == "" {
		return nil, errors.New("the sign-in returned no code")
	}

	tok, err := tokenRequest(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"code":          {cb.Get("code")},
		"code_verifier": {verifier},
		"redirect_uri":  {o.RedirectURI},
		"resource":      {resource},
	})
	if err != nil {
		return nil, err
	}
	claims, err := verifyIDToken(ctx, tok.IDToken, clientID, nonce)
	if err != nil {
		return nil, err
	}
	c := &Credentials{ClientID: clientID, Registered: registered, Subject: claims.Sub, Email: claims.Email}
	if registered {
		c.RedirectURI = o.RedirectURI
	}
	c.apply(tok)
	if !c.hasScope(planScope) {
		return nil, errors.New("ChatGPT plan usage wasn't granted (scope " + planScope + "); sign in again and allow it, or check your OpenAI app's approval")
	}
	if c.Models, err = ListModels(ctx, c.AccessToken); err != nil {
		return nil, err
	}
	return c, nil
}

type tokenReply struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
}

// apply stores a token reply, keeping what it leaves out.
func (c *Credentials) apply(t *tokenReply) {
	c.AccessToken = t.AccessToken
	if t.RefreshToken != "" {
		c.RefreshToken = t.RefreshToken
	}
	if t.IDToken != "" {
		c.IDToken = t.IDToken
	}
	exp := t.ExpiresIn
	if exp <= 0 {
		exp = 3600
	}
	c.ExpiresAt = time.Now().Add(time.Duration(exp) * time.Second).UTC()
	if t.Scope != "" {
		c.Scopes = strings.Fields(t.Scope)
	}
	c.SignedOut = false
}

func (c *Credentials) hasScope(s string) bool {
	for _, x := range c.Scopes {
		if x == s {
			return true
		}
	}
	return false
}

// tokenError is an OAuth error from the token endpoint.
type tokenError struct {
	Code, Description string
	Status            int
}

func (e *tokenError) Error() string {
	return fmt.Sprintf("OpenAI sign-in: %s %s (HTTP %d)", e.Code, e.Description, e.Status)
}

// unusable says whether a refresh error means the sign-in is gone.
func (e *tokenError) unusable() bool {
	switch e.Code {
	case "invalid_grant", "invalid_refresh_token", "token_expired", "refresh_token_expired", "refresh_token_invalidated", "refresh_token_reused", "invalid_client":
		return true
	}
	return false
}

func tokenRequest(ctx context.Context, form url.Values) (*tokenReply, error) {
	return tokenAt(ctx, "/api/accounts/oauth/token", form)
}

func tokenAt(ctx context.Context, path string, form url.Values) (*tokenReply, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, AuthBase+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error            any    `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		_ = json.Unmarshal(b, &e)
		te := &tokenError{Status: resp.StatusCode, Description: e.ErrorDescription}
		switch v := e.Error.(type) {
		case string:
			te.Code = v
		case map[string]any:
			te.Code, _ = v["code"].(string)
			if m, _ := v["message"].(string); te.Description == "" {
				te.Description = m
			}
		}
		return nil, te
	}
	var t tokenReply
	if err := json.Unmarshal(b, &t); err != nil || t.AccessToken == "" {
		return nil, errors.New("OpenAI sign-in: the token answer had no access token")
	}
	return &t, nil
}

// Refresh renews the access token, one process at a time, saving the new
// tokens together. A sign-in that can't be refreshed is marked signed out.
func Refresh(ctx context.Context, a Account) (*Credentials, error) {
	unlock, err := lock(a)
	if err != nil {
		return nil, err
	}
	defer unlock()
	c, err := Load(a) // another process may have refreshed already
	if err != nil {
		return nil, err
	}
	if c.SignedOut {
		return nil, ErrSignedOut
	}
	if time.Until(c.ExpiresAt) > refreshSkew {
		return c, nil
	}
	return refreshLocked(ctx, a, c)
}

// ForceRefresh renews the access token even if it hasn't expired (after
// OpenAI turned it down).
func ForceRefresh(ctx context.Context, a Account, used string) (*Credentials, error) {
	unlock, err := lock(a)
	if err != nil {
		return nil, err
	}
	defer unlock()
	c, err := Load(a)
	if err != nil {
		return nil, err
	}
	if c.SignedOut {
		return nil, ErrSignedOut
	}
	if c.AccessToken != used {
		return c, nil // someone else already renewed it
	}
	return refreshLocked(ctx, a, c)
}

// ErrSignedOut means the supplier must sign in again.
var ErrSignedOut = errors.New("the ChatGPT sign-in expired and can't be refreshed: run batiyao-engine add chatgpt again")

func refreshLocked(ctx context.Context, a Account, c *Credentials) (*Credentials, error) {
	var t *tokenReply
	var err error
	if c.Route == RouteDevice {
		t, err = tokenAt(ctx, "/oauth/token", url.Values{
			"grant_type": {"refresh_token"}, "client_id": {codexClientID}, "refresh_token": {c.RefreshToken},
		})
	} else {
		t, err = tokenRequest(ctx, url.Values{
			"grant_type":    {"refresh_token"},
			"client_id":     {c.ClientID},
			"refresh_token": {c.RefreshToken},
			"resource":      {resource},
		})
	}
	var te *tokenError
	if errors.As(err, &te) && te.unusable() {
		c.SignedOut = true
		_ = Save(a, c)
		return nil, ErrSignedOut
	}
	if err != nil {
		return nil, err
	}
	c.apply(t)
	if c.Route == RouteDevice {
		if id := accountID(c.AccessToken); id != "" {
			c.AccountID = id
		}
	}
	return c, Save(a, c)
}

// Revoke ends the sign-in at OpenAI (best effort).
func Revoke(ctx context.Context, c *Credentials) error {
	if c.Route == RouteDevice {
		return errors.New("--device-code sign-ins can't be revoked from here")
	}
	endpoint := AuthBase + "/oauth/revoke"
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, AuthBase+"/.well-known/openid-configuration", nil); err == nil {
		if resp, err := httpClient.Do(req); err == nil {
			var d struct {
				RevocationEndpoint string `json:"revocation_endpoint"`
			}
			if resp.StatusCode == 200 && json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&d) == nil && d.RevocationEndpoint != "" {
				endpoint = d.RevocationEndpoint
			}
			resp.Body.Close()
		}
	}
	form := url.Values{"token": {c.RefreshToken}, "token_type_hint": {"refresh_token"}, "client_id": {c.ClientID}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("revocation answered %d", resp.StatusCode)
	}
	return nil
}

// ListModels asks which models the plan offers, in OpenAI's order, keeping
// only those it lists for people to pick.
func ListModels(ctx context.Context, token string) ([]Model, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, APIBase+"/models", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return parseModels(resp)
}

// afterThinking is what a window leaves for the question and its answer:
// these models think first, and that counts too. 25,000 tokens are kept for
// it, or a quarter of a small window.
func afterThinking(window int) int {
	if window <= 0 {
		return 0
	}
	return window - min(25000, window/4)
}

func parseModels(resp *http.Response) ([]Model, error) {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("listing your plan's models: HTTP %d", resp.StatusCode)
	}
	var r struct {
		Models []struct {
			Slug        string `json:"slug"`
			DisplayName string `json:"display_name"`
			Visibility  string `json:"visibility"`
			Window      int    `json:"context_window"`
			MaxWindow   int    `json:"max_context_window"`
			Usable      *int   `json:"effective_context_window_percent"`
		} `json:"models"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("listing your plan's models: %w", err)
	}
	var out []Model
	for _, m := range r.Models {
		if m.Visibility == "list" && m.Slug != "" {
			window, percent := m.Window, 95 // as OpenAI's own client takes it
			if window <= 0 {
				window = m.MaxWindow
			}
			if m.Usable != nil && *m.Usable > 0 && *m.Usable <= 100 {
				percent = *m.Usable
			}
			out = append(out, Model{Slug: m.Slug, DisplayName: m.DisplayName, Window: afterThinking(window / 100 * percent)})
		}
	}
	if len(out) == 0 {
		return nil, errors.New("your ChatGPT plan offers no models to this app")
	}
	return out, nil
}

// idClaims are the ID token claims the adapter uses.
type idClaims struct {
	Iss   string `json:"iss"`
	Sub   string `json:"sub"`
	Aud   any    `json:"aud"`
	Exp   int64  `json:"exp"`
	Nonce string `json:"nonce"`
	Email string `json:"email"`
}

// verifyIDToken checks the OpenAI ID token: RS256 signature against
// OpenAI's published keys, issuer, audience (the supplier's app), expiry
// and nonce.
func verifyIDToken(ctx context.Context, tok, clientID, nonce string) (*idClaims, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return nil, errors.New("OpenAI returned no valid ID token")
	}
	var hdr struct {
		Alg, Kid string
	}
	hb, err1 := base64.RawURLEncoding.DecodeString(parts[0])
	pb, err2 := base64.RawURLEncoding.DecodeString(parts[1])
	sig, err3 := base64.RawURLEncoding.DecodeString(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || json.Unmarshal(hb, &hdr) != nil || hdr.Alg != "RS256" {
		return nil, errors.New("OpenAI's ID token could not be read")
	}
	key, err := jwk(ctx, hdr.Kid)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig); err != nil {
		return nil, errors.New("OpenAI's ID token signature didn't verify")
	}
	var c idClaims
	if err := json.Unmarshal(pb, &c); err != nil {
		return nil, err
	}
	audOK := false
	switch a := c.Aud.(type) {
	case string:
		audOK = a == clientID
	case []any:
		for _, x := range a {
			if x == clientID {
				audOK = true
			}
		}
	}
	switch {
	case c.Iss != "https://auth.openai.com":
		return nil, errors.New("the ID token wasn't issued by OpenAI")
	case !audOK:
		return nil, errors.New("the ID token is for a different OpenAI app")
	case time.Now().Unix() > c.Exp+60:
		return nil, errors.New("the ID token has expired")
	case c.Nonce != nonce:
		return nil, errors.New("the ID token doesn't belong to this sign-in (nonce)")
	case c.Sub == "":
		return nil, errors.New("the ID token names no account")
	}
	return &c, nil
}

func jwk(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, AuthBase+"/.well-known/jwks.json", nil)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var set struct {
		Keys []struct {
			Kid, Kty, N, E string
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&set); err != nil {
		return nil, fmt.Errorf("OpenAI's signing keys: %w", err)
	}
	for _, k := range set.Keys {
		if k.Kty != "RSA" || (kid != "" && k.Kid != kid) {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil {
			continue
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}, nil
	}
	return nil, errors.New("OpenAI's signing key for the ID token wasn't found")
}

// Renew is an account's saved sign-in made current, for enrolling its tools
// again without a new sign-in (add chatgpt --refresh): tokens renewed, and
// the plan's models asked for again.
func Renew(ctx context.Context, a Account) (*Credentials, error) {
	if _, err := Load(a); err != nil {
		return nil, fmt.Errorf("%s isn't connected", a.Name)
	}
	c, err := Refresh(ctx, a)
	if err != nil {
		return nil, err
	}
	var models []Model
	if c.Route == RouteDevice {
		models, err = listCodexModels(ctx, c)
	} else {
		models, err = ListModels(ctx, c.AccessToken)
	}
	if err != nil {
		return nil, err
	}
	c.Models = models
	return c, nil
}
