package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GitHubAPI and GitHubRaw are where plugins are read from (tests swap them).
var (
	GitHubAPI = "https://api.github.com"
	GitHubRaw = "https://raw.githubusercontent.com"
)

// Address is a plugin's GitHub address: a repository and, when the person
// named one, a tag, branch or commit.
type Address struct{ Owner, Name, Ref string }

// Repo is "owner/name".
func (a Address) Repo() string { return a.Owner + "/" + a.Name }

// URL is the repository's page.
func (a Address) URL() string { return "https://github.com/" + a.Repo() }

var (
	ownerRe  = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	repoRe   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	refRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/+@-]{0,199}$`)
	commitRe = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// ParseAddress reads github.com/owner/name, with or without https://, and
// /tree/<tag, branch or commit>, /commit/<sha> or /releases/tag/<tag>.
func ParseAddress(s string) (Address, error) {
	bad := fmt.Errorf("%q isn't a plugin's GitHub address: give https://github.com/<owner>/<repository>", clip(s, 200))
	p := strings.TrimSpace(s)
	if i := strings.Index(p, "://"); i >= 0 {
		if !strings.EqualFold(p[:i], "https") {
			return Address{}, bad
		}
		p = p[i+3:]
	}
	p, _, _ = strings.Cut(p, "#")
	p, _, _ = strings.Cut(p, "?")
	parts := strings.Split(strings.TrimRight(p, "/"), "/")
	if len(parts) < 3 || !strings.EqualFold(parts[0], "github.com") && !strings.EqualFold(parts[0], "www.github.com") {
		return Address{}, bad
	}
	a := Address{Owner: parts[1], Name: strings.TrimSuffix(parts[2], ".git")}
	if !ownerRe.MatchString(a.Owner) || !repoRe.MatchString(a.Name) || a.Name == "." || a.Name == ".." {
		return Address{}, bad
	}
	rest := parts[3:]
	switch {
	case len(rest) == 0:
		return a, nil
	case len(rest) >= 2 && (rest[0] == "tree" || rest[0] == "commit"):
		a.Ref = strings.Join(rest[1:], "/")
	case len(rest) >= 3 && rest[0] == "releases" && rest[1] == "tag":
		a.Ref = strings.Join(rest[2:], "/")
	case len(rest) == 1 && rest[0] == "releases", len(rest) == 2 && rest[0] == "releases" && rest[1] == "latest":
	default:
		return Address{}, bad
	}
	if u, err := url.PathUnescape(a.Ref); err == nil {
		a.Ref = u
	}
	if a.Ref != "" && (!refRe.MatchString(a.Ref) || strings.Contains(a.Ref, "..")) {
		return Address{}, bad
	}
	return a, nil
}

// Package is one version of a plugin: its checked manifest and its files.
type Package struct {
	Manifest *Manifest
	Raw      []byte // batiyao-plugin.json
	Icon     []byte
	Files    map[string][]byte
	// Where it came from: a repository and commit, or a developer's folder.
	Repository string
	Commit     string
	Tag        string // "" when it isn't a release
	Pinned     bool   // the address named this tag, branch or commit
}

var errNotFound = errors.New("not found")

func githubGet(ctx context.Context, address, accept string, most int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "batiyao-engine")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("couldn't reach GitHub")
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnprocessableEntity:
		return nil, errNotFound
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
		return nil, fmt.Errorf("GitHub is answering no more requests from this network for now: try again in %s", waitFor(resp.Header.Get("X-Ratelimit-Reset")))
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("GitHub answered %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, most+1))
	if err != nil {
		return nil, errors.New("couldn't read GitHub's answer")
	}
	if int64(len(b)) > most {
		return nil, errTooBig
	}
	return b, nil
}

var errTooBig = errors.New("too big")

// waitFor is how long until GitHub answers again, in words: it counts by the
// hour, and says when that ends.
func waitFor(reset string) string {
	at, err := strconv.ParseInt(reset, 10, 64)
	n := int(math.Ceil(time.Until(time.Unix(at, 0)).Minutes()))
	switch {
	case err != nil || n > 59:
		return "an hour"
	case n < 2:
		return "a minute"
	}
	return fmt.Sprintf("%d minutes", n)
}

// seen are the commits Resolve gave lately, and their tags: adding what was
// just looked at asks GitHub nothing more. It answers a network without
// sign-in only 60 times an hour.
var seen = struct {
	sync.Mutex
	at map[string]seenCommit
}{at: map[string]seenCommit{}}

type seenCommit struct {
	tag  string
	when time.Time
}

func seenKey(a Address, commit string) string {
	return strings.Join([]string{GitHubAPI, strings.ToLower(a.Repo()), a.Ref, commit}, " ")
}

// Seen is the tag of a commit this program found to be an address's in the
// last hour, and whether it did.
func Seen(a Address, commit string) (tag string, ok bool) {
	seen.Lock()
	defer seen.Unlock()
	s, ok := seen.at[seenKey(a, commit)]
	return s.tag, ok && time.Since(s.when) < time.Hour
}

// Resolve finds the commit an address stands for: the latest release's, or
// with none the default branch's; or that of the tag, branch or commit it
// names.
func Resolve(ctx context.Context, a Address) (commit, tag string, err error) {
	defer func() {
		if err != nil {
			return
		}
		seen.Lock()
		defer seen.Unlock()
		for k, s := range seen.at {
			if time.Since(s.when) >= time.Hour {
				delete(seen.at, k)
			}
		}
		seen.at[seenKey(a, commit)] = seenCommit{tag, time.Now()}
	}()
	ref := a.Ref
	repo := GitHubAPI + "/repos/" + a.Repo()
	if ref == "" {
		b, err := githubGet(ctx, repo+"/releases/latest", "application/vnd.github+json", 4<<20)
		if err != nil && !errors.Is(err, errNotFound) {
			return "", "", err
		}
		var r struct {
			Tag    string `json:"tag_name"`
			Branch string `json:"default_branch"`
		}
		_ = json.Unmarshal(b, &r)
		if tag = r.Tag; tag == "" {
			b, err := githubGet(ctx, repo, "application/vnd.github+json", 4<<20)
			if errors.Is(err, errNotFound) {
				return "", "", fmt.Errorf("there is no public repository at %s", a.URL())
			}
			if err != nil {
				return "", "", err
			}
			_ = json.Unmarshal(b, &r)
		}
		switch {
		case tag != "":
			ref = "tags/" + tag
		case r.Branch != "":
			ref = "heads/" + r.Branch
		default:
			return "", "", fmt.Errorf("%s is empty", a.URL())
		}
	} else if !commitRe.MatchString(ref) {
		// A name is looked up as a tag, then as a branch, so what it stands
		// for is the repository's own.
		for _, kind := range []string{"tags/", "heads/"} {
			_, err := githubGet(ctx, repo+"/git/ref/"+kind+escapePath(a.Ref), "", 1<<20)
			if err != nil && !errors.Is(err, errNotFound) {
				return "", "", err
			}
			if err == nil {
				if ref = kind + a.Ref; kind == "tags/" {
					tag = a.Ref
				}
				break
			}
		}
	}
	b, err := githubGet(ctx, repo+"/commits/"+url.PathEscape(ref), "application/vnd.github.sha", 1<<10)
	if errors.Is(err, errNotFound) {
		return "", "", fmt.Errorf("%s has no public tag, branch or commit %q", a.URL(), strings.TrimPrefix(strings.TrimPrefix(ref, "tags/"), "heads/"))
	}
	if err != nil {
		return "", "", err
	}
	if commit = strings.TrimSpace(string(b)); !commitRe.MatchString(commit) {
		return "", "", errors.New("GitHub's answer didn't name a commit")
	}
	if ref == a.Ref {
		if err := owns(ctx, a, commit); err != nil {
			return "", "", err
		}
	}
	return commit, line(tag), nil
}

// owns checks that a commit is on a repository's default branch or at one of
// its tags or branches. GitHub gives anyone's commit in a fork, or a pull
// request, under the address of the repository it was forked from too.
func owns(ctx context.Context, a Address, commit string) error {
	repo := GitHubAPI + "/repos/" + a.Repo()
	const accept = "application/vnd.github+json"
	b, err := githubGet(ctx, repo, accept, 4<<20)
	if err != nil && !errors.Is(err, errNotFound) {
		return err
	}
	var r struct {
		Branch string `json:"default_branch"`
	}
	if json.Unmarshal(b, &r) == nil && r.Branch != "" {
		// The second page is without the files that differ.
		b, err := githubGet(ctx, repo+"/compare/"+url.PathEscape(r.Branch)+"..."+commit+"?per_page=1&page=2", accept, 16<<20)
		if err != nil && !errors.Is(err, errNotFound) && !errors.Is(err, errTooBig) {
			return err
		}
		var c struct {
			Status string `json:"status"`
		}
		if err == nil && json.Unmarshal(b, &c) == nil && (c.Status == "behind" || c.Status == "identical") {
			return nil
		}
	}
	for _, list := range []string{"/tags", "/branches"} {
		b, err := githubGet(ctx, repo+list+"?per_page=100", accept, 16<<20)
		if err != nil && !errors.Is(err, errNotFound) {
			return err
		}
		var l []struct {
			Commit struct {
				SHA string `json:"sha"`
			} `json:"commit"`
		}
		_ = json.Unmarshal(b, &l)
		for _, x := range l {
			if x.Commit.SHA == commit {
				return nil
			}
		}
	}
	return fmt.Errorf("commit %s isn't on the main branch of %s, nor one of its tags or branches: it can be from someone else's copy of it. Give a release, a tag or a branch", commit[:12], a.URL())
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// Fetch reads a plugin at one commit and checks it by the plugin page's
// rules. Nothing of it runs.
func Fetch(ctx context.Context, a Address, commit, tag string) (*Package, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	get := func(p string, most int64) ([]byte, error) {
		b, err := githubGet(ctx, GitHubRaw+"/"+a.Repo()+"/"+commit+"/"+escapePath(p), "", most)
		if errors.Is(err, errNotFound) {
			return nil, fmt.Errorf("the repository has no %s at this commit", p)
		}
		return b, err
	}
	p, err := read(get, a.Repo())
	if err != nil {
		return nil, err
	}
	p.Repository, p.Commit, p.Tag, p.Pinned = a.URL(), commit, tag, a.Ref != ""
	return p, nil
}

// FetchManifest reads only a plugin's manifest at one commit.
func FetchManifest(ctx context.Context, a Address, commit string) (*Manifest, error) {
	raw, err := githubGet(ctx, GitHubRaw+"/"+a.Repo()+"/"+commit+"/"+ManifestFile, "", 1<<20)
	if err != nil {
		return nil, err
	}
	return ParseManifest(raw, a.Repo())
}

// ReadFolder reads a developer's own plugin from a folder.
func ReadFolder(dir string) (*Package, error) {
	root, err := os.OpenRoot(dir) // nothing outside it, links included
	if err != nil {
		return nil, err
	}
	defer root.Close()
	p, err := read(func(p string, most int64) ([]byte, error) {
		f, err := root.Open(filepath.FromSlash(p))
		if err != nil {
			return nil, fmt.Errorf("the folder has no %s that can be read", p)
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, most+1))
		if err == nil && int64(len(b)) > most {
			err = errTooBig
		}
		return b, err
	}, "")
	if err != nil {
		return nil, err
	}
	p.Repository, _ = filepath.Abs(dir)
	p.Commit, p.Pinned = p.Hash()[:40], true
	return p, nil
}

func read(get func(path string, most int64) ([]byte, error), repo string) (*Package, error) {
	raw, err := get(ManifestFile, 1<<20)
	if errors.Is(err, errTooBig) {
		return nil, fmt.Errorf("%s is over 1 MB", ManifestFile)
	}
	if err != nil {
		return nil, err
	}
	m, err := ParseManifest(raw, repo)
	if err != nil {
		return nil, err
	}
	p := &Package{Manifest: m, Raw: raw, Files: map[string][]byte{}}
	if p.Icon, err = get(m.Icon, int64(limits().Icon)); err != nil {
		if errors.Is(err, errTooBig) {
			return nil, fmt.Errorf("the plugin's icon is over %d KB", limits().Icon>>10)
		}
		return nil, err
	}
	c, err := png.DecodeConfig(bytes.NewReader(p.Icon))
	if l := limits(); err != nil || c.Width != c.Height || c.Width < l.IconMinPixels || c.Width > l.IconMaxPixels {
		return nil, fmt.Errorf("the plugin's icon must be a square PNG, %d to %d pixels wide", l.IconMinPixels, l.IconMaxPixels)
	}
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		total int
		first error
		slots = make(chan struct{}, 6)
	)
	for _, f := range m.Files {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			mu.Lock()
			stop := first != nil
			mu.Unlock()
			if stop {
				return
			}
			most := int64(limits().Files)
			if f == m.EntryPoint {
				most = int64(limits().Entry)
			}
			b, err := get(f, most)
			mu.Lock()
			defer mu.Unlock()
			if errors.Is(err, errTooBig) {
				err = fmt.Errorf("%s is over %d MB", f, most>>20)
			}
			if total += len(b); err == nil && total > limits().Files {
				err = fmt.Errorf("the plugin's files are over %d MB together", limits().Files>>20)
			}
			if err != nil && first == nil {
				first = err
			}
			p.Files[f] = b
		}()
	}
	wg.Wait()
	if first != nil {
		return nil, first
	}
	return p, nil
}

// Hash is one SHA-256 of everything in the package.
func (p *Package) Hash() string {
	names := make([]string, 0, len(p.Files))
	for f := range p.Files {
		names = append(names, f)
	}
	sort.Strings(names)
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s\n", sum(p.Raw), sum(p.Icon))
	for _, f := range names {
		fmt.Fprintf(&b, "%s %s\n", sum(p.Files[f]), f)
	}
	return sum([]byte(b.String()))
}
