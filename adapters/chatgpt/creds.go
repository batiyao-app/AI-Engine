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
	"regexp"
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
	hostIDFile  = "chatgpt-host-id"
	refreshSkew = 5 * time.Minute

	// Agreement is printed when a supplier connects.
	Agreement = "Use is under your own agreement with OpenAI."

	// PaidUse is printed with Agreement when OpenAI registers the engine
	// for the supplier (its open-source flow).
	PaidUse = "OpenAI's no-registration sign-in is for open-source and locally hosted use; to serve others for pay, settle it with OpenAI first: https://openai.com/form/sign-in-with-chatgpt-interest/"
)

// Model is one model the supplier's plan offers.
type Model struct {
	Slug        string `json:"slug"`
	DisplayName string `json:"display_name,omitempty"`
	// Window is the tokens one request may use, where OpenAI's list says:
	// what is left for the question and its answer after the model's
	// thinking. 0 where it doesn't.
	Window int `json:"window,omitempty"`
}

// Credentials are the supplier's sign-in: the only thing the adapter keeps.
type Credentials struct {
	ClientID     string    `json:"client_id"`              // registered, or issued by OpenAI for this account
	Registered   bool      `json:"registered,omitempty"`   // the supplier's own registered app (--client-id)
	Route        string    `json:"route,omitempty"`        // "" Sign in with ChatGPT, or RouteDevice
	AccountID    string    `json:"account_id,omitempty"`   // the ChatGPT account (RouteDevice)
	RedirectURI  string    `json:"redirect_uri,omitempty"` // a registered app's callback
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

// Account is one connected ChatGPT account: its name is the engine's
// server name for it ("chatgpt", or "chatgpt-<label>" for another), and its
// sign-in lives in <name>.json in the engine's home. Each keeps its own
// client ID and tokens; one account's client ID never goes with another's
// tokens.
type Account struct {
	Home, Name string
}

// DefaultName is the first account's name.
const DefaultName = "chatgpt"

// AccountName is the server name for a label ("" is the first account).
func AccountName(label string) (string, error) {
	if label == "" {
		return DefaultName, nil
	}
	if !labelPattern.MatchString(label) {
		return "", errors.New("--account is a short label: lowercase letters, digits and -")
	}
	return DefaultName + "-" + label, nil
}

var labelPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

// IsAccountName says whether a server name is a ChatGPT account's.
func IsAccountName(name string) bool {
	return name == DefaultName || strings.HasPrefix(name, DefaultName+"-") && labelPattern.MatchString(strings.TrimPrefix(name, DefaultName+"-"))
}

// Path is where the account's sign-in lives.
func (a Account) Path() string { return filepath.Join(a.Home, a.Name+".json") }

// Load reads the credentials.
func Load(a Account) (*Credentials, error) {
	b, err := os.ReadFile(a.Path())
	if err != nil {
		return nil, err
	}
	var c Credentials
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", a.Path(), err)
	}
	return &c, nil
}

// Save writes the credentials atomically, readable by the owner only.
func Save(a Account, c *Credentials) error {
	home := a.Home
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
	return os.Rename(tmp.Name(), a.Path())
}

// Delete removes the credentials.
func Delete(a Account) error {
	err := os.Remove(a.Path())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// SignedOut says whether the adapter is connected but its sign-in can no
// longer be used (or it isn't connected at all).
func SignedOut(a Account) bool {
	c, err := Load(a)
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
func lock(a Account) (func(), error) {
	p := filepath.Join(a.Home, "."+a.Name+".lock")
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
	// clientID, when given, must be the one the sign-in was made with.
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var c Credentials
	if err := json.Unmarshal(b, &c); err != nil || c.RefreshToken == "" {
		return nil, fmt.Errorf("%s isn't a ChatGPT sign-in made by batiyao-engine add chatgpt", file)
	}
	if c.Route == RouteDevice {
		return nil, errors.New("a --device-code sign-in isn't imported: run add chatgpt --device-code on this machine (it needs no browser)")
	}
	if CheckClientID(c.ClientID) != nil {
		return nil, fmt.Errorf("%s has no OpenAI client ID", file)
	}
	if clientID != "" && c.ClientID != clientID {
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
