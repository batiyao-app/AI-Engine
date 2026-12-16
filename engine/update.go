package engine

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ReleasesAPI is where `update` looks for releases (tests point it at a fake).
var ReleasesAPI = "https://api.github.com/repos/batiyao-app/AI-Engine/releases/latest"

// Latest is the newest release.
type Latest struct {
	Version string // without the v
	Newer   bool   // than this engine
	asset   string // URL of this machine's program
	sums    string // URL of SHA256SUMS
}

// AssetName is this machine's program in a release.
func AssetName() string {
	n := "batiyao-engine-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		n += ".exe"
	}
	return n
}

var updateClient = &http.Client{Timeout: 5 * time.Minute}

func get(ctx context.Context, u string, max int64) ([]byte, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	req.Header.Set("User-Agent", "batiyao-engine/"+Version)
	resp, err := updateClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: HTTP %d", u, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%s: too large", u)
	}
	return b, err
}

// CheckLatest asks GitHub for the newest release.
func CheckLatest(ctx context.Context) (*Latest, error) {
	b, err := get(ctx, ReleasesAPI, 1<<20)
	if err != nil {
		return nil, fmt.Errorf("looking for the latest release: %w", err)
	}
	var r struct {
		Tag    string `json:"tag_name"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(b, &r); err != nil || r.Tag == "" {
		return nil, errors.New("the release answer wasn't understood")
	}
	l := &Latest{Version: strings.TrimPrefix(r.Tag, "v")}
	l.Newer = newer(l.Version, Version)
	for _, a := range r.Assets {
		switch a.Name {
		case AssetName():
			l.asset = a.URL
		case "SHA256SUMS":
			l.sums = a.URL
		}
	}
	return l, nil
}

// newer reports whether version a is after b (X.Y.Z; a -suffix is older).
func newer(a, b string) bool {
	pa, pb := parts(a), parts(b)
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func parts(v string) [4]int {
	var p [4]int
	core, pre, _ := strings.Cut(v, "-")
	for i, s := range strings.SplitN(core, ".", 3) {
		p[i], _ = strconv.Atoi(s)
	}
	if pre == "" {
		p[3] = 1 // a release is after its pre-releases
	}
	return p
}

// Update installs the release in place of this program, checked against
// the release's SHA256SUMS. The running engine restarts into it.
func Update(ctx context.Context, l *Latest) (string, error) {
	if l.asset == "" || l.sums == "" {
		return "", fmt.Errorf("release %s has no %s or SHA256SUMS", l.Version, AssetName())
	}
	sums, err := get(ctx, l.sums, 64<<10)
	if err != nil {
		return "", err
	}
	want := ""
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) == 2 && strings.TrimPrefix(f[1], "*") == AssetName() {
			want = strings.ToLower(f[0])
		}
	}
	if len(want) != 64 {
		return "", fmt.Errorf("SHA256SUMS of %s doesn't list %s", l.Version, AssetName())
	}
	bin, err := get(ctx, l.asset, 512<<20)
	if err != nil {
		return "", err
	}
	if h := sha256.Sum256(bin); hex.EncodeToString(h[:]) != want {
		return "", errors.New("the download doesn't match SHA256SUMS; nothing was changed")
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	return exe, replaceProgram(exe, bin)
}

func replaceProgram(exe string, bin []byte) error {
	tmp := exe + ".new"
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		return fmt.Errorf("can't write beside %s: %w", exe, err)
	}
	if runtime.GOOS == "windows" {
		// A running program can be renamed but not overwritten.
		old := exe + ".old"
		_ = os.Remove(old)
		if err := os.Rename(exe, old); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	if err := os.Rename(tmp, exe); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
