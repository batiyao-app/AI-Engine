package engine

import (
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
	"sync"
	"time"

	"github.com/batiyao-app/AI-Engine/protocol"
)

// ReleasesAPI is where `update` looks for releases (tests point it at a fake).
var ReleasesAPI = "https://api.github.com/repos/batiyao-app/AI-Engine/releases/latest"

// Latest is the newest release.
type Latest struct {
	Version string // without the v
	Newer   bool   // than this engine
	tag     string
	asset   string // URL of this machine's program
	sums    string // URL of SHA256SUMS
	sig     string // URL of SHA256SUMS.sig, Batiyao's signature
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
	l := &Latest{Version: strings.TrimPrefix(r.Tag, "v"), tag: r.Tag}
	l.Newer = newer(l.Version, Version)
	for _, a := range r.Assets {
		switch a.Name {
		case AssetName():
			l.asset = a.URL
		case "SHA256SUMS":
			l.sums = a.URL
		case "SHA256SUMS.sig":
			l.sig = a.URL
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

// Update installs the release in place of this program, only if Batiyao
// signed it: SHA256SUMS.sig must verify against the pinned release key
// (protocol.ReleaseKey) and list this file's hash. The running engine
// restarts into it.
func Update(ctx context.Context, l *Latest) (string, error) {
	updating.Lock()
	defer updating.Unlock()
	if l.asset == "" || l.sums == "" {
		return "", fmt.Errorf("release %s has no %s or SHA256SUMS; nothing was changed", l.Version, AssetName())
	}
	if l.sig == "" {
		return "", fmt.Errorf("release %s isn't signed by Batiyao yet (no SHA256SUMS.sig); nothing was changed. A new release may not be signed yet: try again in a few minutes", l.Version)
	}
	sums, err := get(ctx, l.sums, 64<<10)
	if err != nil {
		return "", err
	}
	sig, err := get(ctx, l.sig, 64<<10)
	if err != nil {
		return "", err
	}
	list, err := protocol.VerifyRelease(protocol.ReleaseKey, l.tag, sums, sig)
	if err != nil {
		return "", fmt.Errorf("release %s isn't one Batiyao signed (%v); nothing was changed", l.Version, err)
	}
	want := list[AssetName()]
	if len(want) != 64 {
		return "", fmt.Errorf("Batiyao's signed list for %s has no %s; nothing was changed", l.Version, AssetName())
	}
	bin, err := get(ctx, l.asset, 512<<20)
	if err != nil {
		return "", err
	}
	if h := sha256.Sum256(bin); hex.EncodeToString(h[:]) != want {
		return "", errors.New("the download doesn't match Batiyao's signed list; nothing was changed")
	}
	exe, err := programPath()
	if err != nil {
		return "", err
	}
	return exe, replaceProgram(exe, bin)
}

// updating keeps two updates (by itself and by its owner) from crossing.
var updating sync.Mutex

// programPath is this program's file, links followed (tests point it at
// a copy, so an update never replaces the test binary).
var programPath = func() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	return exe, nil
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
	if runtime.GOOS != "windows" {
		// The program it replaces stays beside it, to go back by hand
		// (on Windows that is the .old file).
		_ = os.Remove(exe + ".previous")
		_ = os.Link(exe, exe+".previous")
	}
	if err := os.Rename(tmp, exe); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
