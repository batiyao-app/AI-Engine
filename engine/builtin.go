package engine

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/batiyao-app/AI-Engine/adapters/chatgpt"
)

// ChatGPTServer is the name of the built-in ChatGPT adapter's server.
const ChatGPTServer = "chatgpt"

// builtinCommand is how the engine starts a built-in adapter: itself, as a
// stdio MCP server. Its tools are external, so it is started fresh for
// each request and stopped after.
func (e *Engine) builtinCommand(name string) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return []string{exe, "adapter", name, e.home}, nil
}

// isBuiltin says whether a server is the engine's own adapter.
func isBuiltin(s MCPServer, name string) bool {
	return s.Name == name && len(s.Command) >= 3 && s.Command[1] == "adapter" && s.Command[2] == name
}

// AddChatGPT connects the supplier's ChatGPT plan: it keeps their sign-in
// (owner-only, in the engine's home) and enrols the adapter's tools, one
// per kind and model, checked like any MCP server's.
func (e *Engine) AddChatGPT(ctx context.Context, c *chatgpt.Credentials, live bool, say func(string)) ([]ToolReport, error) {
	if err := chatgpt.Save(e.home, c); err != nil {
		return nil, err
	}
	cmd, err := e.builtinCommand(ChatGPTServer)
	if err != nil {
		return nil, err
	}
	return e.Add(ctx, MCPServer{Name: ChatGPTServer, Command: cmd}, live, say)
}

// RemoveChatGPT ends the sign-in at OpenAI (best effort), deletes the
// tokens and forgets the adapter's tools.
func (e *Engine) RemoveChatGPT(ctx context.Context) error {
	c, cerr := chatgpt.Load(e.home)
	if cerr == nil {
		if err := chatgpt.Revoke(ctx, c); err != nil {
			fmt.Fprintln(os.Stderr, "Couldn't confirm the sign-in was revoked at OpenAI; you can also disconnect the app in ChatGPT Settings.")
		}
		if err := chatgpt.Delete(e.home); err != nil {
			return err
		}
	}
	if err := e.Remove(ChatGPTServer); err != nil && cerr != nil {
		return errors.New("ChatGPT isn't connected")
	}
	return nil
}

// withdrawn says whether a server's tools are out of rotation now: a
// built-in adapter whose sign-in expired and can't be refreshed.
func (e *Engine) withdrawn(server string) bool {
	for _, s := range e.cfg.Servers {
		if isBuiltin(s, ChatGPTServer) && s.Name == server {
			return chatgpt.SignedOut(e.home)
		}
	}
	return false
}
