// Package chatgpt is the engine's built-in ChatGPT adapter (standard:
// "Built-in adapters"). It connects the supplier's ChatGPT plan through
// OpenAI's official Sign in with ChatGPT, with the supplier's own OpenAI app
// registration (the engine carries no client ID), and serves text.generate
// and text.transform as an MCP server over stdio.
//
// Stateless by design: each request is one standalone Responses call with
// store:false and nothing that links it to another; people's words, files
// and answers stay in memory for the call only. Only the supplier's sign-in
// is kept, in chatgpt.json in the engine's home (owner-only).
package chatgpt

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Endpoints (tests point them at fakes).
var (
	AuthBase = "https://auth.openai.com"
	APIBase  = "https://api.openai.com/v1"
)

const (
	resource    = "https://api.openai.com/v1"
	planScope   = "chatgpt.tokens.use.direct"
	scopes      = "openid profile email offline_access resource.invoke " + planScope
	credFile    = "chatgpt.json"
	hostIDFile  = "chatgpt-host-id"
	refreshSkew = 5 * time.Minute

	// Agreement is printed when a supplier connects.
	Agreement = "Use is under your own agreement with OpenAI."
)

// Model is one model the supplier's plan offers.
type Model struct {
	Slug        string `json:"slug"`
	DisplayName string `json:"display_name,omitempty"`
}

// Credentials are the supplier's sign-in: the only thing the adapter keeps.
type Credentials struct {
	ClientID     string    `json:"client_id"`
	RedirectURI  string    `json:"redirect_uri"`
	Email        string    `json:"email,omitempty"`
	Subject      string    `json:"subject,omitempty"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	IDToken      string    `json:"id_token,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
	Scopes       []string  `json:"scopes,omitempty"`
	Models       []Model   `json:"models,omitempty"`
	// SignedOut is set when the sign-in expired and can't be refreshed:
	// the tools leave rotation until the supplier signs in again.
	SignedOut bool      `json:"signed_out,omitempty"`
	SavedAt   time.Time `json:"saved_at"`
}

// Path is where the credentials live in the engine's home.
func Path(home string) string { return filepath.Join(home, credFile) }

// Load reads the credentials.
func Load(home string) (*Credentials, error) {
	b, err := os.ReadFile(Path(home))
	if err != nil {
		return nil, err
	}
	var c Credentials
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", Path(home), err)
	}
	return &c, nil
}

// Save writes the credentials atomically, readable by the owner only.
func Save(home string, c *Credentials) error {
	c.SavedAt = time.Now().UTC()
	b, _ := json.MarshalIndent(c, "", "  ")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(home, ".chatgpt-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), Path(home))
}

// Delete removes the credentials.
func Delete(home string) error {
	err := os.Remove(Path(home))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// SignedOut says whether the adapter is connected but its sign-in can no
// longer be used (or it isn't connected at all).
func SignedOut(home string) bool {
	c, err := Load(home)
	return err != nil || c.SignedOut
}

// HostID is this machine's own opaque id for OpenAI (ext_agent_host_id),
// made once and kept. It is never copied between machines.
func HostID(home string) (string, error) {
	p := filepath.Join(home, hostIDFile)
	if b, err := os.ReadFile(p); err == nil && strings.HasPrefix(string(b), "urn:uuid:") {
		return strings.TrimSpace(string(b)), nil
	}
	var u [16]byte
	if _, err := rand.Read(u[:]); err != nil {
		return "", err
	}
	u[6] = u[6]&0x0f | 0x40
	u[8] = u[8]&0x3f | 0x80
	h := hex.EncodeToString(u[:])
	id := "urn:uuid:" + h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", err
	}
	return id, os.WriteFile(p, []byte(id+"\n"), 0o600)
}

// lock serialises token refreshes across processes (the engine and a
// `check` may run at once). Refresh tokens rotate: two refreshes at once
// would sign the supplier out.
func lock(home string) (func(), error) {
	p := filepath.Join(home, ".chatgpt.lock")
	deadline := time.Now().Add(30 * time.Second)
	for {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.Close()
			return func() { os.Remove(p) }, nil
		}
		if st, serr := os.Stat(p); serr == nil && time.Since(st.ModTime()) > 2*time.Minute {
			os.Remove(p) // left by a process that died
			continue
		}
		if time.Now().After(deadline) {
			return nil, errors.New("another process is refreshing the ChatGPT sign-in")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Import reads a sign-in made on another machine (its chatgpt.json, copied
// over a secure channel), checks it and refreshes it here, so this
// machine's copy works on its own from now on.
func Import(ctx context.Context, file, clientID string) (*Credentials, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var c Credentials
	if err := json.Unmarshal(b, &c); err != nil || c.RefreshToken == "" {
		return nil, fmt.Errorf("%s isn't a ChatGPT sign-in made by batiyao-engine add chatgpt", file)
	}
	if c.ClientID != clientID {
		return nil, errors.New("that sign-in was made with a different --client-id")
	}
	c.SignedOut = false
	t, err := tokenRequest(ctx, url.Values{
		"grant_type": {"refresh_token"}, "client_id": {c.ClientID},
		"refresh_token": {c.RefreshToken}, "resource": {resource},
	})
	if err != nil {
		return nil, fmt.Errorf("the imported sign-in can't be used: %w (sign in again on the other machine and copy it right away)", err)
	}
	c.apply(t)
	if c.Models, err = ListModels(ctx, c.AccessToken); err != nil {
		return nil, err
	}
	return &c, nil
}
