package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/batiyao-app/AI-Engine/adapters/chatgpt"
)

// ChatGPTServer is the name of the first ChatGPT account's server; another
// account is "chatgpt-<label>".
const ChatGPTServer = chatgpt.DefaultName

// builtinCommand is how the engine starts a built-in adapter: itself, as a
// stdio MCP server. Its tools are external, so it is started fresh for
// each request and stopped after.
func (e *Engine) builtinCommand(adapter, name string) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return []string{exe, "adapter", adapter, e.home, name}, nil
}

// chatgptAccount says whether a server is one of the built-in ChatGPT
// adapter's accounts, and which.
func (e *Engine) chatgptAccount(s MCPServer) (chatgpt.Account, bool) {
	if len(s.Command) < 4 || s.Command[1] != "adapter" || s.Command[2] != "chatgpt" || !chatgpt.IsAccountName(s.Name) {
		return chatgpt.Account{}, false
	}
	return chatgpt.Account{Home: e.home, Name: s.Name}, true
}

// AddChatGPT connects one of the supplier's ChatGPT accounts: it keeps the
// sign-in (owner-only, in the engine's home) and enrols the adapter's
// tools, one per kind and model, checked like any MCP server's.
func (e *Engine) AddChatGPT(ctx context.Context, name string, c *chatgpt.Credentials, live bool, say func(string)) ([]ToolReport, error) {
	if !chatgpt.IsAccountName(name) {
		return nil, fmt.Errorf("%q isn't a ChatGPT account name", name)
	}
	if err := chatgpt.Save(chatgpt.Account{Home: e.home, Name: name}, c); err != nil {
		return nil, err
	}
	cmd, err := e.builtinCommand("chatgpt", name)
	if err != nil {
		return nil, err
	}
	return e.Add(ctx, MCPServer{Name: name, Command: cmd}, live, say)
}

// ChatGPTSignIn is an account's saved sign-in, if any.
func (e *Engine) ChatGPTSignIn(name string) (*chatgpt.Credentials, error) {
	return chatgpt.Load(chatgpt.Account{Home: e.home, Name: name})
}

// RemoveChatGPT ends an account's sign-in at OpenAI, deletes its tokens and
// forgets its tools. It says whether OpenAI confirmed the revocation.
func (e *Engine) RemoveChatGPT(ctx context.Context, name string) (revoked bool, err error) {
	a := chatgpt.Account{Home: e.home, Name: name}
	c, cerr := chatgpt.Load(a)
	if cerr == nil {
		revoked = chatgpt.Revoke(ctx, c) == nil
		if err := chatgpt.Delete(a); err != nil {
			return revoked, err
		}
	}
	if err := e.Remove(name); err != nil && cerr != nil {
		return false, errors.New(name + " isn't connected")
	}
	return revoked, nil
}

// withdrawn says whether a server's tools are out of rotation now: a
// built-in adapter whose sign-in expired and can't be refreshed.
func (e *Engine) withdrawn(server string) bool {
	for _, s := range e.cfg.Servers {
		if a, ok := e.chatgptAccount(s); ok && s.Name == server {
			return chatgpt.SignedOut(a)
		}
	}
	return false
}

// noteBuiltinFailure tells the supplier, in the engine's log, why a
// built-in adapter turned a request down (its plan's limit, say). The
// message names no person and carries none of their content.
func (e *Engine) noteBuiltinFailure(server string, res json.RawMessage) {
	for _, s := range e.cfg.Servers {
		if _, ok := e.chatgptAccount(s); !ok || s.Name != server {
			continue
		}
		var r struct {
			IsError bool `json:"isError"`
			SC      struct {
				Code, Message string
			} `json:"structuredContent"`
		}
		if json.Unmarshal(res, &r) == nil && r.IsError {
			log.Printf("%s: %s %s", server, r.SC.Code, r.SC.Message)
		}
	}
}
