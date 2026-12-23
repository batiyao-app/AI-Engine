//go:build !windows

package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sync"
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
	if dir := os.Getenv("BATIYAO_HELPER_PIDS"); dir != "" {
		_ = os.WriteFile(fmt.Sprintf("%s/%d", dir, os.Getpid()), nil, 0o600)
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
		if m.Method == "initialize" && mode == "slow" {
			time.Sleep(600 * time.Millisecond)
		}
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

// helperPIDs lists the helper servers started since dir was made.
func helperPIDs(t *testing.T, dir string) []int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var pids []int
	for _, e := range entries {
		var pid int
		if _, err := fmt.Sscan(e.Name(), &pid); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

func helperEngine(t *testing.T, mode string) (*Engine, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("BATIYAO_HELPER_MCP", mode)
	t.Setenv("BATIYAO_HELPER_PIDS", dir)
	cfg, _ := json.Marshal(map[string]any{"servers": []map[string]any{{"name": "h", "command": []string{os.Args[0], "-test.run=^TestHelperStdioMCP$"}}}})
	return openWith(t, string(cfg)), dir
}

// Four first uses at once start one server, which closeClients ends; and a
// server still starting when closeClients runs stops itself (the server's
// reading of 5756fd0: a template's files asked for at once after a connect
// each started one).
func TestOneServerPerNameAndNoneAfterClose(t *testing.T) {
	e, dir := helperEngine(t, "slow")
	var wg sync.WaitGroup
	got := make([]*mcpClient, 4)
	for i := range got {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, err := e.client(context.Background(), "h")
			if err != nil {
				t.Error(err)
			}
			got[i] = c
		}(i)
	}
	wg.Wait()
	for _, c := range got[1:] {
		if c != got[0] {
			t.Fatal("first uses at once got different sessions")
		}
	}
	if pids := helperPIDs(t, dir); len(pids) != 1 {
		t.Fatalf("%d servers started for one name", len(pids))
	}
	e.closeClients()
	for _, pid := range helperPIDs(t, dir) {
		if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
			t.Fatalf("server %d still there: %v", pid, err)
		}
	}

	// A start under way when the engine closes.
	e2, dir2 := helperEngine(t, "slow")
	done := make(chan error, 1)
	go func() { _, err := e2.client(context.Background(), "h"); done <- err }()
	time.Sleep(150 * time.Millisecond)
	e2.closeClients()
	if err := <-done; err != errEngineClosed {
		t.Fatalf("a start during close: %v, want errEngineClosed", err)
	}
	for _, pid := range helperPIDs(t, dir2) {
		if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
			t.Fatalf("server %d started during close is still there: %v", pid, err)
		}
	}
	if _, err := e2.client(context.Background(), "h"); err != errEngineClosed {
		t.Fatalf("after close: %v", err)
	}

	// The first to ask gives up before the server is ready: the start goes
	// on for the next one, who gets it.
	e3, dir3 := helperEngine(t, "slow")
	short, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	first := make(chan error, 1)
	go func() { _, err := e3.client(short, "h"); first <- err }()
	time.Sleep(20 * time.Millisecond)
	c, err := e3.client(context.Background(), "h")
	if err != nil {
		t.Fatalf("the patient second caller: %v", err)
	}
	if err := <-first; err != context.DeadlineExceeded {
		t.Fatalf("the short first caller: %v, want its own deadline", err)
	}
	if c2, _ := e3.client(context.Background(), "h"); c2 != c {
		t.Fatal("the server started for the first caller wasn't kept")
	}
	if pids := helperPIDs(t, dir3); len(pids) != 1 {
		t.Fatalf("%d servers started", len(pids))
	}
	e3.closeClients()
	for _, pid := range helperPIDs(t, dir3) {
		if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
			t.Fatalf("server %d still there: %v", pid, err)
		}
	}
}
