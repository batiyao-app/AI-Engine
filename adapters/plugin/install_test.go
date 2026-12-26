package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func icon(w, h int) []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h)))
	return b.Bytes()
}

// manifest is a good one, changed by edit.
func manifest(edit func(m map[string]any)) []byte {
	m := map[string]any{
		"batiyao_plugin": "1.1", "name": "good-plugin", "display_name": "Good", "version": "1.2.3", "description": "Does good.",
		"author": map[string]any{"name": "A", "url": "https://a.example"}, "repository": "https://github.com/Acme/Good.git", "license": "MIT",
		"privacy_policy": "https://a.example/privacy", "age_rating": "13+", "icon": "icon.png", "entry_point": "dist/index.js",
		"files": []any{"dist/index.js", "dist/words.json"}, "tools": []any{tool("write", "text.generate", `{"prompt":{"type":"string"}}`)},
		"user_config": map[string]any{
			"token": map[string]any{"type": "string", "title": "Token", "sensitive": true, "required": true, "sent_to": []any{"https://API.example.com"}},
			"size":  map[string]any{"type": "number", "title": "Size", "default": 4},
		},
		"allowed_hosts": []any{"https://api.example.com/", "wss://live.example.com:443"},
		"host_purposes": map[string]any{"https://api.example.com": "Makes it.", "wss://live.example.com": "Hears it."},
		"storage":       true, "capabilities": []any{},
	}
	if edit != nil {
		edit(m)
	}
	b, _ := json.Marshal(m)
	return b
}

func TestManifest(t *testing.T) {
	m, err := ParseManifest(manifest(nil), "acme/good")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Hosts) != 2 || m.Hosts[1] != (Host{"wss://live.example.com", "Hears it."}) || len(m.Settings) != 2 || m.Author != "A" || !m.Storage || len(m.Missing()) != 0 {
		t.Errorf("%+v", m)
	}
	set := func(k string, v any) func(map[string]any) { return func(m map[string]any) { m[k] = v } }
	for want, edit := range map[string]func(map[string]any){
		"needs a newer engine":               set("batiyao_plugin", "1.9"),
		"batiyao_plugin must be":             set("batiyao_plugin", 1.1),
		"name is 3 to 40":                    set("name", "../x"),
		"display_name is":                    set("display_name", strings.Repeat("x", 41)),
		"description is":                     set("description", ""),
		"semantic version":                   set("version", "1.2"),
		"age_rating is":                      set("age_rating", "12+"),
		"author is missing":                  set("author", nil),
		"privacy_policy":                     set("privacy_policy", "http://a.example"),
		"repository must be":                 set("repository", "https://github.com/other/good"),
		"files is missing":                   set("files", []any{}),
		"not a path in the repository":       set("files", []any{"../up.js"}),
		"a plugin's files are":               set("files", []any{"run.sh"}),
		"entry_point must be listed":         set("entry_point", "other.js"),
		"entry_point must be a JavaScript":   set("entry_point", "dist/words.json"),
		"icon must be a path":                set("icon", "/etc/x.png"),
		"tools is missing":                   set("tools", nil),
		"at most 5 addresses":                set("allowed_hosts", []any{"https://a.com", "https://b.com", "https://c.com", "https://d.com", "https://e.com", "https://f.com"}),
		`allowed_hosts lists "http://a`:      set("allowed_hosts", []any{"http://a.com"}),
		`allowed_hosts lists "https://127`:   set("allowed_hosts", []any{"https://127.0.0.1"}),
		`allowed_hosts lists "https://[::1`:  set("allowed_hosts", []any{"https://[::1]"}),
		`allowed_hosts lists "https://loca`:  set("allowed_hosts", []any{"https://localhost"}),
		`allowed_hosts lists "https://nas.`:  set("allowed_hosts", []any{"https://nas.local"}),
		`allowed_hosts lists "https://a.co`:  set("allowed_hosts", []any{"https://a.com/path"}),
		`allowed_hosts lists "https://*`:     set("allowed_hosts", []any{"https://*.a.com"}),
		`allowed_hosts lists "https://21307`: set("allowed_hosts", []any{"https://2130706433"}),
		"Batiyao's own addresses":            set("allowed_hosts", []any{"https://api.batiyao.com"}),
		"isn't in allowed_hosts":             set("allowed_hosts", []any{"https://api.example.com"}),
		"needs a sentence for":               set("host_purposes", map[string]any{"https://api.example.com": "x"}),
		"at most 100 characters":             set("host_purposes", map[string]any{"https://api.example.com": strings.Repeat("x", 101)}),
		"needs sent_to":                      set("user_config", map[string]any{"t": map[string]any{"type": "string", "title": "T", "sensitive": true}}),
		"which isn't in allowed_hosts":       set("user_config", map[string]any{"t": map[string]any{"type": "string", "title": "T", "sensitive": true, "sent_to": []any{"https://evil.com"}}}),
		"is a string, number or boolean":     set("user_config", map[string]any{"t": map[string]any{"type": "file", "title": "T"}}),
		"needs a title":                      set("user_config", map[string]any{"t": map[string]any{"type": "string"}}),
		"has a default that isn't":           set("user_config", map[string]any{"t": map[string]any{"type": "number", "title": "T", "default": "x"}}),
		"sign_in needs":                      set("sign_in", []any{map[string]any{"id": "x", "title": "X"}}),
		"capabilities must be []":            set("capabilities", []any{"camera"}),
	} {
		if _, err := ParseManifest(manifest(edit), "acme/good"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
	}
	m, err = ParseManifest(manifest(func(m map[string]any) {
		m["batiyao_plugin"] = "1.2"
		m["files"] = []any{"dist/index.js", "a.wasm"}
		m["sign_in"] = []any{signInEntry(nil)}
	}), "")
	if err != nil || len(m.Missing()) != 0 || len(m.SignIns) != 1 {
		t.Fatalf("%v %+v", err, m)
	}
}

func TestAddress(t *testing.T) {
	for in, want := range map[string]Address{
		"https://github.com/a/b":                       {"a", "b", ""},
		"github.com/a/b.git":                           {"a", "b", ""},
		" https://www.github.com/a/b/ ":                {"a", "b", ""},
		"https://github.com/a/b/tree/v1.2.0":           {"a", "b", "v1.2.0"},
		"https://github.com/a/b/tree/feature/x":        {"a", "b", "feature/x"},
		"https://github.com/a/b/releases/tag/v1%2B2":   {"a", "b", "v1+2"},
		"https://github.com/a/b/releases/latest":       {"a", "b", ""},
		"https://github.com/a/b/commit/abcdef0?x=1#y":  {"a", "b", "abcdef0"},
		"https://GitHub.com/batiyao-app/plugin-sample": {"batiyao-app", "plugin-sample", ""},
	} {
		if got, err := ParseAddress(in); err != nil || got != want {
			t.Errorf("%s: %+v %v", in, got, err)
		}
	}
	for _, in := range []string{"", "a/b", "http://github.com/a/b", "https://gitlab.com/a/b", "https://github.com.evil.com/a/b", "https://evil.com/github.com/a/b", "https://github.com/a", "https://github.com/a/..", "https://github.com/-a/b",
		"https://github.com/a/b/tree/../../x", "https://github.com/a/b/tree/x%2F..%2Fy", "https://github.com/a/b/issues/1", "https://github.com@evil.com/a/b", "https://github.com/a b/c"} {
		if got, err := ParseAddress(in); err == nil {
			t.Errorf("%s: %+v", in, got)
		}
	}
}

const sha = "0123456789abcdef0123456789abcdef01234567"

// github is a pretend GitHub with one repository.
func github(t *testing.T, files map[string][]byte, answers map[string]string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p, ok := strings.CutPrefix(r.URL.EscapedPath(), "/raw/Acme/Good/"+sha+"/"); ok {
			if b, ok := files[p]; ok {
				_, _ = w.Write(b)
				return
			}
		}
		if a, ok := answers[strings.TrimPrefix(r.URL.EscapedPath(), "/api/repos/Acme/Good")]; ok {
			if a == "403" {
				w.WriteHeader(403)
				return
			}
			_, _ = w.Write([]byte(a))
			return
		}
		w.WriteHeader(404)
	}))
	api, raw := GitHubAPI, GitHubRaw
	GitHubAPI, GitHubRaw = srv.URL+"/api", srv.URL+"/raw"
	t.Cleanup(func() { GitHubAPI, GitHubRaw = api, raw; srv.Close() })
}

func TestGitHub(t *testing.T) {
	files := map[string][]byte{ManifestFile: manifest(nil), "icon.png": icon(256, 256), "dist/index.js": []byte("1"), "dist/words.json": []byte("{}")}
	answers := map[string]string{"/releases/latest": `{"tag_name":"v1.2.3"}`, "": `{"default_branch":"main"}`, "/commits/tags%2Fv1.2.3": sha, "/commits/heads%2Fmain": sha, "/commits/0123456": sha, "/commits/" + sha: sha,
		"/git/ref/tags/v1.2.3": "{}", "/git/ref/heads/main": "{}", "/compare/main..." + sha: `{"status":"behind"}`}
	github(t, files, answers)
	ctx := context.Background()
	a, _ := ParseAddress("https://github.com/Acme/Good")
	commit, tag, err := Resolve(ctx, a)
	if err != nil || commit != sha || tag != "v1.2.3" {
		t.Fatal(commit, tag, err)
	}
	for ref, want := range map[string]string{"v1.2.3": "v1.2.3", "main": "", "0123456": ""} {
		if commit, tag, err := Resolve(ctx, Address{"Acme", "Good", ref}); err != nil || commit != sha || tag != want {
			t.Error(ref, commit, tag, err)
		}
	}
	if _, _, err := Resolve(ctx, Address{"Acme", "Good", "nope"}); err == nil || !strings.Contains(err.Error(), "no public tag") {
		t.Error(err)
	}
	if _, _, err := Resolve(ctx, Address{"Acme", "None", ""}); err == nil || !strings.Contains(err.Error(), "no public repository") {
		t.Error(err)
	}
	delete(answers, "/releases/latest")
	if commit, tag, err := Resolve(ctx, a); err != nil || commit != sha || tag != "" {
		t.Error("with no release: ", commit, tag, err)
	}
	answers["/releases/latest"] = "403"
	if _, _, err := Resolve(ctx, a); err == nil || !strings.Contains(err.Error(), "try again in an hour") {
		t.Error(err)
	}

	p, err := Fetch(ctx, a, sha, "v1.2.3")
	if err != nil || p.Repository != "https://github.com/Acme/Good" || string(p.Files["dist/index.js"]) != "1" || len(p.Files) != 2 {
		t.Fatalf("%+v %v", p, err)
	}
	for want, change := range map[string]func(){
		"no dist/words.json":      func() { delete(files, "dist/words.json") },
		"icon is over 256 KB":     func() { files["icon.png"] = make([]byte, builtIn.Icon+1) },
		"must be a square PNG":    func() { files["icon.png"] = icon(300, 256) },
		"dist/index.js is over 5": func() { files["dist/index.js"] = make([]byte, builtIn.Entry+1) },
		"over 20 MB together": func() {
			files["dist/index.js"] = make([]byte, builtIn.Entry)
			files["dist/words.json"] = make([]byte, 16<<20)
		},
		"no " + ManifestFile: func() { delete(files, ManifestFile) },
		"repository must be the re": func() {
			files[ManifestFile] = manifest(func(m map[string]any) { m["repository"] = "https://github.com/x/y" })
		},
	} {
		keep := map[string][]byte{}
		for k, v := range files {
			keep[k] = v
		}
		change()
		if _, err := Fetch(ctx, a, sha, ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
		clear(files)
		for k, v := range keep {
			files[k] = v
		}
	}
}

func folder(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "dist"), 0o755)
	for f, b := range map[string][]byte{ManifestFile: manifest(nil), "icon.png": icon(512, 512), "dist/index.js": []byte("1"), "dist/words.json": []byte("{}")} {
		if err := os.WriteFile(filepath.Join(dir, f), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestKeepAndCheck(t *testing.T) {
	dir := folder(t)
	p, err := ReadFolder(dir)
	if err != nil || len(p.Commit) != 40 || p.Tag != "" {
		t.Fatal(p, err)
	}
	if runtime.GOOS != "windows" {
		// A link out of the folder isn't followed.
		_ = os.Remove(filepath.Join(dir, "dist", "words.json"))
		_ = os.Symlink("/etc/hosts", filepath.Join(dir, "dist", "words.json"))
		if _, err := ReadFolder(dir); err == nil {
			t.Error("it read a file outside the folder")
		}
	}
	home := t.TempDir()
	id, err := p.Save(home)
	if err != nil {
		t.Fatal(err)
	}
	if id2, err := p.Save(home); err != nil || id2 == id {
		t.Fatal(id2, err)
	}
	q, rec, err := Load(home, "good-plugin", id)
	if err != nil || len(rec.Kinds) != 1 || rec.Kinds[0] != (Kind{"text.generate", "acme/one", "external:acme", "write"}) || !rec.Pinned || q.Hash() != p.Hash() {
		t.Fatal(q, rec, err)
	}
	_ = filepath.Walk(home, func(f string, fi os.FileInfo, err error) error {
		if runtime.GOOS != "windows" && f != home && fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("others can read %s", f)
		}
		return nil
	})
	at := filepath.Join(Folder(home, "good-plugin"), id, "files", "dist", "index.js")
	_ = os.WriteFile(at, []byte("2"), 0o600)
	if _, _, err := Load(home, "good-plugin", id); err == nil || !strings.Contains(err.Error(), "changed since you added it (dist/index.js)") {
		t.Error(err)
	}
	for _, bad := range [][2]string{{"../x", id}, {"good-plugin", "../../x"}, {"none-here", id}} {
		if _, _, err := Load(home, bad[0], bad[1]); err == nil {
			t.Errorf("loaded %v", bad)
		}
	}
	if Delete(home, "../"+filepath.Base(home)) == nil || Delete(home, "") == nil {
		t.Error("it would delete anything")
	}
}

func TestSettings(t *testing.T) {
	m, _ := ParseManifest(manifest(nil), "")
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	type set = map[string]json.RawMessage
	var need *NeedsSetting
	if _, err := m.MergeSettings(nil, nil); !errors.As(err, &need) || need.Setting.Key != "token" {
		t.Error(err)
	}
	if _, err := m.MergeSettings(set{"token": raw(`"a"`)}, set{"token": raw(`" "`)}); !errors.As(err, &need) {
		t.Error("cleared a needed one: ", err)
	}
	if _, err := m.MergeSettings(nil, set{"token": raw(`5`)}); err == nil || !strings.Contains(err.Error(), "Token must be a string") {
		t.Error(err)
	}
	if _, err := m.MergeSettings(nil, set{"nope": raw(`5`)}); err == nil || !strings.Contains(err.Error(), "no setting") {
		t.Error(err)
	}
	v, err := m.MergeSettings(set{"token": raw(`"old"`), "gone": raw(`1`), "size": raw(`7`)}, set{"token": raw(`" new "`), "size": raw(`null`)})
	if b, _ := json.Marshal(v); err != nil || string(b) != `{"token":"new"}` {
		t.Errorf("%s %v", b, err)
	}
	home := t.TempDir()
	p, err := ReadFolder(folder(t))
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Save(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveSettings(home, m.Name, id, v); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(settingsFile(home, m.Name, id)); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Error(fi.Mode())
	}
	if got := LoadSettings(home, m.Name, id); string(got["token"]) != `"new"` {
		t.Error(got)
	}
	if r, err := Ready(home, m.Name, id); err != nil || len(r.Settings) != 1 || r.Data == "" || len(r.Agreed) != 1 {
		t.Error(r.Settings, err)
	}
}

func TestSweep(t *testing.T) {
	home := t.TempDir()
	mk := func(p string, age time.Duration) string {
		p = filepath.Join(home, "plugins", p)
		_ = os.MkdirAll(p, 0o700)
		_ = os.Chtimes(p, time.Now().Add(-age), time.Now().Add(-age))
		return p
	}
	used, old, young := "v-"+sha+"-00000001", "v-"+sha+"-00000002", "v-"+sha+"-00000003"
	keep := []string{mk("one/"+used, time.Hour), mk("one/"+young, time.Minute), mk("one/storage", time.Hour), mk("new-one/x", 0), mk(".cache", time.Hour)}
	gone := []string{mk("one/"+old, time.Hour), mk("one/.new-123", time.Hour), mk("removed", time.Hour)}
	Sweep(home, map[string][]string{"one": {used}})
	for _, p := range keep {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("swept %s", p)
		}
	}
	for _, p := range gone {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("kept %s", p)
		}
	}
}
