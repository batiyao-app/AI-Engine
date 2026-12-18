package chatgpt

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The --device-code route (standard: "add chatgpt --device-code", the one
// named exception to "Official interfaces only"). It is not Sign in with
// ChatGPT: it uses the Codex CLI's sign-in and ChatGPT's own Codex endpoint,
// as OpenClaw does. The engine prints DeviceWarning when a supplier
// connects with it.
const (
	RouteDevice = "device-code"

	codexClientID   = "app_EMoamEEZ73f0CkXaXp7hrann" // the Codex CLI's public sign-in
	deviceCallback  = "https://auth.openai.com/deviceauth/callback"
	deviceVerifyURL = "https://auth.openai.com/codex/device"
	originator      = "batiyao_engine"
	accountClaim    = "https://api.openai.com/auth"

	DeviceWarning = "--device-code is not Sign in with ChatGPT. It uses the Codex CLI's sign-in and ChatGPT's own Codex endpoint (chatgpt.com/backend-api). OpenAI doesn't document or offer these to other apps, it may stop working at any time, and OpenAI may restrict an account that uses it. Whether to use it is yours, under your own agreement with OpenAI."
)

// CodexBase is ChatGPT's Codex endpoint (tests point it at a fake).
var CodexBase = "https://chatgpt.com/backend-api/codex"

func deviceHeaders(req *http.Request) {
	req.Header.Set("originator", originator)
	req.Header.Set("User-Agent", "batiyao-engine")
}

func postJSON(ctx context.Context, u string, body any) (int, []byte, error) {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	deviceHeaders(req)
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	return resp.StatusCode, rb, nil
}

// DeviceLogin signs in with a code the person enters on any device.
// CodeShower is an out that shows the device code itself (the desktop app,
// through the control API), not only as text.
type CodeShower interface {
	ShowCode(link, code string)
}

func DeviceLogin(ctx context.Context, out io.Writer) (*Credentials, error) {
	st, b, err := postJSON(ctx, AuthBase+"/api/accounts/deviceauth/usercode", map[string]string{"client_id": codexClientID})
	if err != nil {
		return nil, err
	}
	if st != http.StatusOK {
		return nil, deviceRefused(st, b)
	}
	var uc struct {
		DeviceAuthID string `json:"device_auth_id"`
		UserCode     string `json:"user_code"`
		UserCodeAlt  string `json:"usercode"`
		Interval     any    `json:"interval"`
	}
	_ = json.Unmarshal(b, &uc)
	if uc.UserCode == "" {
		uc.UserCode = uc.UserCodeAlt
	}
	if uc.DeviceAuthID == "" || uc.UserCode == "" {
		return nil, errors.New("OpenAI's device code answer was incomplete")
	}
	interval := 5 * time.Second
	switch v := uc.Interval.(type) {
	case float64:
		if v >= 1 {
			interval = time.Duration(v) * time.Second
		}
	case string:
		var n int
		if _, err := fmt.Sscan(v, &n); err == nil && n >= 1 {
			interval = time.Duration(n) * time.Second
		}
	}
	fmt.Fprintf(out, "\nOn any device, open %s and enter the code:\n\n  %s\n\nWaiting (up to 15 minutes)...\n", deviceVerifyURL, uc.UserCode)
	if s, ok := out.(CodeShower); ok {
		s.ShowCode(deviceVerifyURL, uc.UserCode)
	}

	deadline := time.Now().Add(15 * time.Minute)
	var code, verifier string
	for code == "" {
		if time.Now().After(deadline) {
			return nil, errors.New("the device code expired; run it again")
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
		st, b, err := postJSON(ctx, AuthBase+"/api/accounts/deviceauth/token", map[string]string{"device_auth_id": uc.DeviceAuthID, "user_code": uc.UserCode})
		if err != nil {
			continue // a network hiccup: keep polling
		}
		switch st {
		case http.StatusOK:
			var t struct {
				AuthorizationCode string `json:"authorization_code"`
				CodeVerifier      string `json:"code_verifier"`
			}
			_ = json.Unmarshal(b, &t)
			if t.AuthorizationCode == "" || t.CodeVerifier == "" {
				return nil, errors.New("OpenAI's device authorization was incomplete")
			}
			code, verifier = t.AuthorizationCode, t.CodeVerifier
		case http.StatusForbidden, http.StatusNotFound:
			// not entered yet
		default:
			return nil, deviceRefused(st, b)
		}
	}
	tok, err := tokenAt(ctx, "/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "client_id": {codexClientID}, "code": {code},
		"code_verifier": {verifier}, "redirect_uri": {deviceCallback},
	})
	if err != nil {
		return nil, err
	}
	c := &Credentials{Route: RouteDevice, ClientID: codexClientID}
	c.apply(tok)
	c.AccountID = accountID(c.AccessToken)
	if c.AccountID == "" {
		c.AccountID = accountID(c.IDToken)
	}
	if c.AccountID == "" {
		return nil, errors.New("OpenAI's sign-in named no ChatGPT account")
	}
	if e := claim(c.IDToken, "email"); e != "" {
		c.Email = e
	}
	if c.Models, err = listCodexModels(ctx, c); err != nil {
		return nil, err
	}
	return c, nil
}

// claim reads an unverified JWT claim (only to label the account; the
// tokens are checked by OpenAI on every call).
func claims(tok string) map[string]any {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return nil
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func claim(tok, key string) string {
	s, _ := claims(tok)[key].(string)
	return s
}

func accountID(tok string) string {
	a, _ := claims(tok)[accountClaim].(map[string]any)
	s, _ := a["chatgpt_account_id"].(string)
	return s
}

func codexRequest(ctx context.Context, c *Credentials, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, CodexBase+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.AccessToken)
	req.Header.Set("chatgpt-account-id", c.AccountID)
	deviceHeaders(req)
	return req, nil
}

// listCodexModels asks which models the plan offers on this route.
func listCodexModels(ctx context.Context, c *Credentials) ([]Model, error) {
	req, _ := codexRequest(ctx, c, http.MethodGet, "/models?client_version=1.0.0", nil)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return parseModels(resp)
}

// SecuritySettings is where a ChatGPT account turns device code sign-in on.
const SecuritySettings = "https://chatgpt.com/#settings/Security"

// deviceRefused passes on what OpenAI said, in the engine's words.
func deviceRefused(status int, body []byte) error {
	var e struct {
		Error   any    `json:"error"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	_ = json.Unmarshal(body, &e)
	msg := e.Message
	switch v := e.Error.(type) {
	case string:
		if msg == "" {
			msg = v
		}
	case map[string]any:
		if m, _ := v["message"].(string); m != "" {
			msg = m
		}
	}
	if msg == "" {
		msg = e.Detail
	}
	msg = strings.Join(strings.Fields(msg), " ")
	if len(msg) > 400 {
		msg = msg[:400]
	}
	// OpenAI's text names the Codex CLI's command; this is the engine's.
	msg = strings.ReplaceAll(msg, "codex login --device-auth", "batiyao-engine add chatgpt --device-code")
	low := strings.ToLower(msg)
	if strings.Contains(low, "device code") && (strings.Contains(low, "enable") || strings.Contains(low, "settings")) {
		return fmt.Errorf("OpenAI: %s\nTurn on device code sign-in at %s (Settings → Security), then run batiyao-engine add chatgpt --device-code again", msg, SecuritySettings)
	}
	if msg != "" {
		return fmt.Errorf("OpenAI turned down the device sign-in (HTTP %d): %s", status, msg)
	}
	return fmt.Errorf("OpenAI turned down the device sign-in (HTTP %d). If device code sign-in is off for your ChatGPT account, turn it on at %s (Settings → Security); otherwise use the browser sign-in", status, SecuritySettings)
}
