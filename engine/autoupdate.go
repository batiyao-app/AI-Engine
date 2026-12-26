package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Engines update themselves (standard §7, engine 0.21.0). The running
// engine asks Batiyao about every hour for the newest release it signed,
// installs it only after the same checks as `batiyao-engine update`
// (Batiyao's signature with the pinned key, and the file's hash on the
// signed list), and its watcher then finishes the requests it is running
// and restarts into it. Owners who must pin turn it off: `batiyao-engine
// update --auto off`, or `run --no-auto-update` for one run. Development
// builds, and a program inside an app (which updates it), never update
// themselves. An update changes the program only, never the tools.

var (
	// UpdateEvery is how often a running engine looks; UpdateFirst is the
	// shortest wait after it starts (plus up to four times that, so
	// machines don't all ask at once).
	UpdateEvery = time.Hour
	UpdateFirst = 2 * time.Minute
	// ReleaseDownload is where a release's files are (tests point it at a fake).
	ReleaseDownload = "https://github.com/batiyao-app/AI-Engine/releases/download/"
)

// releaseTag is a release, not a pre-release: only those install themselves.
var releaseTag = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

// CheckSigned asks Batiyao (GET /api/v1/engine/releases on server) for the
// newest release it signed and accepts that has this machine's program.
// Both `update` and self-update install only from it, so an engine never
// restarts into a build Batiyao would refuse. The list only points the
// way: Update still checks Batiyao's signature itself.
func CheckSigned(ctx context.Context, server string) (*Latest, error) {
	b, err := get(ctx, strings.TrimRight(server, "/")+"/api/v1/engine/releases", 4<<20)
	if err != nil {
		return nil, fmt.Errorf("asking Batiyao for its releases: %w", err)
	}
	var r struct {
		Releases []struct {
			Tag   string            `json:"tag"`
			Files map[string]string `json:"files"`
		} `json:"releases"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, errors.New("Batiyao's list of releases wasn't understood")
	}
	best, hash := "", ""
	for _, x := range r.Releases {
		if !releaseTag.MatchString(x.Tag) || x.Files[AssetName()] == "" {
			continue
		}
		if best == "" || newer(x.Tag[1:], best[1:]) {
			best, hash = x.Tag, x.Files[AssetName()]
		}
	}
	if best == "" {
		return nil, fmt.Errorf("Batiyao lists no release with %s", AssetName())
	}
	base := ReleaseDownload + url.PathEscape(best) + "/"
	return &Latest{Version: best[1:], Newer: newer(best[1:], Version), tag: best,
		asset: base + AssetName(), sums: base + "SHA256SUMS", sig: base + "SHA256SUMS.sig", listed: hash}, nil
}

// NoAutoUpdate says why this program never updates itself, or "".
func NoAutoUpdate() string {
	if strings.Contains(Version, "-") {
		return "this is a development build (" + Version + ")"
	}
	exe, err := programPath()
	if err != nil {
		return "can't find this program: " + err.Error()
	}
	if strings.Contains(filepath.ToSlash(exe), ".app/Contents/") {
		return "this program is inside an app, which updates it"
	}
	return ""
}

// UpdateSettings reads, from the config in home, the Batiyao server and
// whether the owner lets this engine update itself.
func UpdateSettings(home string) (server string, on bool) {
	var c Config
	if b, err := os.ReadFile(filepath.Join(home, "config.json")); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	if c.Server == "" {
		c.Server = "https://api.batiyao.com"
	}
	return c.Server, !c.NoAutoUpdate
}

// SetAutoUpdate keeps the owner's choice in config.json.
func (e *Engine) SetAutoUpdate(on bool) error {
	return e.change(func(c *Config) error { c.NoAutoUpdate = !on; return nil })
}

// AutoUpdate looks for a newer release until ctx ends or one is installed
// (then the watcher restarts the engine into it). settings is read before
// each look, so the owner can turn it off at any time; logf records every
// step.
func AutoUpdate(ctx context.Context, settings func() (server string, on bool), logf func(string, ...any)) {
	if why := NoAutoUpdate(); why != "" {
		logf("updating by itself is off: %s", why)
		return
	}
	wait := UpdateFirst + rand.N(4*UpdateFirst)
	failed, unreachable := "", 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = UpdateEvery - UpdateEvery/12 + rand.N(UpdateEvery/6)
		server, on := settings()
		if !on {
			continue
		}
		l, err := CheckSigned(ctx, server)
		if err != nil {
			// Said once, and again after a day of trying.
			if unreachable%24 == 0 {
				logf("couldn't look for a newer engine: %v", err)
			}
			unreachable++
			continue
		}
		unreachable = 0
		if !l.Newer {
			continue
		}
		logf("installing engine %s by itself (this is %s); checking Batiyao's signature first", l.Version, Version)
		exe, err := Update(ctx, l)
		if err != nil {
			if failed != l.Version {
				logf("engine %s not installed: %v", l.Version, err)
				failed = l.Version
			}
			continue
		}
		logf("installed engine %s at %s; it starts once the running requests finish", l.Version, exe)
		return
	}
}
