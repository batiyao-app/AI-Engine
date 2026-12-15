package engine

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Found is an AI server Setup recognised on this machine.
type Found struct {
	Kind   string // "ollama", "openai", "comfyui" or "wis"
	URL    string
	Models []string
	// WIS: its models and what each can do, when its key is in WIS_KEY.
	WIS []WISModel
}

// WISModel is one model a WIS has, as its /v1/models describes it.
type WISModel struct {
	ID           string   `json:"id"`
	Capabilities []string `json:"capabilities"`
	State        string   `json:"state"`
}

func (m WISModel) can(c string) bool {
	for _, x := range m.Capabilities {
		if x == c {
			return true
		}
	}
	return false
}

// Discover finds the AI servers running on this machine without assuming
// their ports: it lists the TCP ports something listens on here and asks
// each one what it is. The usual ports are asked too, in case the listing
// is not available.
func Discover() []Found {
	addrs := map[string]bool{}
	for _, a := range listening() {
		addrs[a] = true
	}
	for _, p := range []int{11434, 8080, 8188, 1234, 8000} {
		addrs[fmt.Sprintf("127.0.0.1:%d", p)] = true
	}
	list := make([]string, 0, len(addrs))
	for a := range addrs {
		list = append(list, a)
	}
	sort.Strings(list)

	client := &http.Client{Timeout: 1500 * time.Millisecond}
	var (
		mu    sync.Mutex
		found []Found
		wg    sync.WaitGroup
		slots = make(chan struct{}, 16)
	)
	for _, a := range list {
		wg.Add(1)
		slots <- struct{}{}
		go func(a string) {
			defer wg.Done()
			defer func() { <-slots }()
			if f, ok := identify(client, "http://"+a); ok {
				mu.Lock()
				found = append(found, f)
				mu.Unlock()
			}
		}(a)
	}
	wg.Wait()
	// Ollama first, then other text servers, then ComfyUI; by address within.
	rank := map[string]int{"ollama": 0, "openai": 1, "wis": 2, "comfyui": 3}
	sort.Slice(found, func(i, j int) bool {
		if rank[found[i].Kind] != rank[found[j].Kind] {
			return rank[found[i].Kind] < rank[found[j].Kind]
		}
		return found[i].URL < found[j].URL
	})
	return found
}

// identify asks one address whether it is Ollama, an OpenAI-compatible
// server (llama.cpp, vLLM, LM Studio...) or ComfyUI.
func identify(client *http.Client, base string) (Found, bool) {
	getJSON := func(path string, out any) bool {
		resp, err := client.Get(base + path)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(out) == nil
	}
	var tags struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if getJSON("/api/tags", &tags) && tags.Models != nil {
		f := Found{Kind: "ollama", URL: base}
		for _, m := range tags.Models {
			f.Models = append(f.Models, m.Name)
		}
		return f, len(f.Models) > 0
	}
	// WIS: a bare liveness answer, and its own error shape on /v1/health.
	var live struct {
		OK *bool `json:"ok"`
	}
	if getJSON("/healthz", &live) && live.OK != nil && *live.OK {
		if f, ok := identifyWIS(client, base); ok {
			return f, true
		}
	}
	var stats struct {
		System map[string]any `json:"system"`
	}
	if getJSON("/system_stats", &stats) && stats.System != nil {
		return Found{Kind: "comfyui", URL: base}, true
	}
	var models struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if getJSON("/v1/models", &models) && len(models.Data) > 0 {
		f := Found{Kind: "openai", URL: base}
		for _, m := range models.Data {
			f.Models = append(f.Models, m.ID)
		}
		return f, true
	}
	return Found{}, false
}

// listening is every address on this machine with a TCP listener, as an
// address this machine can dial ("127.0.0.1:port" for any-address and
// loopback listeners).
func listening() []string {
	var raw []string
	switch runtime.GOOS {
	case "linux":
		for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
			raw = append(raw, procListeners(f)...)
		}
	case "darwin":
		out, _ := exec.Command("lsof", "-nP", "-iTCP", "-sTCP:LISTEN").Output()
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && fields[len(fields)-1] == "(LISTEN)" {
				raw = append(raw, fields[len(fields)-2])
			}
		}
	case "windows":
		out, _ := exec.Command("netstat", "-an", "-p", "TCP").Output()
		out6, _ := exec.Command("netstat", "-an", "-p", "TCPv6").Output()
		for _, line := range strings.Split(string(out)+"\n"+string(out6), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 4 && strings.EqualFold(fields[3], "LISTENING") {
				raw = append(raw, fields[1])
			}
		}
	}
	seen := map[string]bool{}
	var addrs []string
	for _, r := range raw {
		a, ok := dialable(r)
		if ok && !seen[a] {
			seen[a] = true
			addrs = append(addrs, a)
		}
	}
	return addrs
}

// dialable turns a listener's local address into one to dial, skipping
// system ports.
func dialable(local string) (string, bool) {
	i := strings.LastIndex(local, ":")
	if i < 0 {
		return "", false
	}
	host, port := strings.Trim(local[:i], "[]"), local[i+1:]
	p, err := strconv.Atoi(port)
	if err != nil || p < 1024 {
		return "", false
	}
	ip := net.ParseIP(host)
	if host == "*" || ip == nil || ip.IsUnspecified() || ip.IsLoopback() {
		return "127.0.0.1:" + port, true
	}
	return net.JoinHostPort(ip.String(), port), true
}

// procListeners reads Linux's table of TCP sockets for those listening.
func procListeners(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	sc.Scan() // header
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 4 || fields[3] != "0A" { // 0A is LISTEN
			continue
		}
		hexIP, hexPort, ok := strings.Cut(fields[1], ":")
		if !ok {
			continue
		}
		port, err := strconv.ParseUint(hexPort, 16, 16)
		if err != nil {
			continue
		}
		b, err := hex.DecodeString(hexIP)
		if err != nil || (len(b) != 4 && len(b) != 16) {
			continue
		}
		// The kernel prints each 32-bit word in host (little-endian) order.
		for w := 0; w < len(b); w += 4 {
			b[w], b[w+1], b[w+2], b[w+3] = b[w+3], b[w+2], b[w+1], b[w]
		}
		out = append(out, net.JoinHostPort(net.IP(b).String(), strconv.Itoa(int(port))))
	}
	return out
}

// identifyWIS confirms a WIS at base and, when WIS_KEY is set, lists its
// models.
func identifyWIS(client *http.Client, base string) (Found, bool) {
	get := func(path string) (*http.Response, error) {
		req, _ := http.NewRequest(http.MethodGet, base+path, nil)
		if k := os.Getenv("WIS_KEY"); k != "" {
			req.Header.Set("Authorization", "Bearer "+k)
		}
		return client.Do(req)
	}
	resp, err := get("/v1/models")
	if err != nil {
		return Found{}, false
	}
	defer resp.Body.Close()
	f := Found{Kind: "wis", URL: base}
	switch resp.StatusCode {
	case 401:
		var e struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if json.NewDecoder(resp.Body).Decode(&e) != nil || e.Error.Code != "unauthorized" {
			return Found{}, false
		}
		return f, true
	case 200:
		var m struct {
			Models []WISModel `json:"models"`
		}
		if json.NewDecoder(resp.Body).Decode(&m) != nil {
			return Found{}, false
		}
		for _, x := range m.Models {
			if x.State != "unavailable" {
				f.WIS = append(f.WIS, x)
			}
		}
		return f, true
	}
	return Found{}, false
}
