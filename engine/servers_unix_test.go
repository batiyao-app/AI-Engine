//go:build !windows

package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// TestHelperStdioMCP is a stdio MCP server when BATIYAO_HELPER_MCP is set:
// "plain" ends when its input ends; "stubborn" keeps running; "grandchild"
// leaves a program holding its output open when it ends.
func TestHelperStdioMCP(t *testing.T) {
	mode := os.Getenv("BATIYAO_HELPER_MCP")
	if mode == "" {
		t.Skip("only run as a server by TestCloseClientsReapsServers")
	}
	if mode == "grandchild" {
		sleep := exec.Command("sleep", "10")
		sleep.Stdout = os.Stdout
		_ = sleep.Start()
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var m struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID == nil {
			continue
		}
		var result any = map[string]any{}
		if m.Method == "initialize" {
			result = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "helper"}}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
		fmt.Println(string(out))
	}
	if mode == "stubborn" {
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

// The servers an engine started end with it and are reaped: abhinava-ubuntu's
// engine held 25 dead servers, one for each time it reopened (a self-test,
// an add) before replacing its program in place.
func TestCloseClientsReapsServers(t *testing.T) {
	for _, mode := range []string{"plain", "stubborn", "grandchild"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("BATIYAO_HELPER_MCP", mode)
			cfg, _ := json.Marshal(map[string]any{"servers": []map[string]any{{"name": "h", "command": []string{os.Args[0], "-test.run=^TestHelperStdioMCP$"}}}})
			e := openWith(t, string(cfg))
			c, err := e.client(context.Background(), "h")
			if err != nil {
				t.Fatal(err)
			}
			pid := c.cmd.Process.Pid
			e.closeClients()
			if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
				t.Fatalf("server %d is still there after closeClients (running or unreaped): %v", pid, err)
			}
			if len(e.clients) != 0 {
				t.Fatal("closeClients left a session")
			}
		})
	}
}
