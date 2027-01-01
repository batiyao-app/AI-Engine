package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// Latest is the newest release Batiyao accepts (CheckSigned).
type Latest struct {
	Version string // without the v
	Newer   bool   // than this engine
	tag     string
	asset   string // URL of this machine's program
	sums    string // URL of SHA256SUMS
	sig     string // URL of SHA256SUMS.sig, Batiyao's signature
	listed  string // this program's hash on Batiyao's list of accepted builds
}

// AssetName is this machine's program in a release.
func AssetName() string {
	n := "batiyao-engine-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		n += ".exe"
	}
	return n
}

var updateClient = &http.Client{}

// quietWait is how long a download may bring nothing before it is given up.
// There is no limit for the whole of it: a slow line gets there too.
var quietWait = time.Minute

func get(ctx context.Context, u string, max int64) ([]byte, error) {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	quiet := time.AfterFunc(quietWait, func() { stop(fmt.Errorf("%s: nothing came for %s", u, quietWait)) })
	defer quiet.Stop()
	b, err := fetch(ctx, u, max, quiet)
	if err != nil && ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	return b, err
}

func fetch(ctx context.Context, u string, max int64, quiet *time.Timer) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "batiyao-engine/"+Version)
	resp, err := updateClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: HTTP %d", u, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(movingReader{resp.Body, quiet}, max+1))
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%s: too large", u)
	}
	return b, err
}

// movingReader starts quiet again whenever something came.
type movingReader struct {
	r     io.Reader
	quiet *time.Timer
}

func (m movingReader) Read(b []byte) (int, error) {
	n, err := m.r.Read(b)
	if n > 0 {
		m.quiet.Reset(quietWait)
	}
	return n, err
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
// signed it and accepts it: SHA256SUMS.sig must verify against the pinned
// release key (protocol.ReleaseKey) and list this file's hash, and Batiyao's
// list of accepted builds (CheckSigned) must carry the same hash, or the
// engine would be refused when it restarts. The running engine restarts
// into it.
func Update(ctx context.Context, l *Latest) (string, error) {
	updating.Lock()
	defer updating.Unlock()
	if l.asset == "" || l.sums == "" {
		return "", fmt.Errorf("release %s has no %s or SHA256SUMS; nothing was changed", l.Version, AssetName())
	}
	if len(l.listed) != 64 {
		return "", fmt.Errorf("Batiyao doesn't list %s for release %s yet; nothing was changed. A new release may not be signed yet: try again in a few minutes", AssetName(), l.Version)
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
	if !strings.EqualFold(want, l.listed) {
		return "", fmt.Errorf("Batiyao's list of accepted builds and the signed SHA256SUMS disagree about %s %s; nothing was changed", AssetName(), l.Version)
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
