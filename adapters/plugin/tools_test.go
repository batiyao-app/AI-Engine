package plugin

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/spec"
)

// js is a JSON object written the short way.
func js(s string) (m map[string]any) {
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		panic(s + ": " + err.Error())
	}
	return m
}

const pic = `{"type":"string","contentEncoding":"base64","description":"A PNG or JPEG picture, at most 8 MB."}`

// tool is a marked one with these properties.
func tool(name, kind, props string) map[string]any {
	return map[string]any{"name": name, "description": "Makes it.", "inputSchema": map[string]any{"type": "object", "properties": js(props)},
		"outputSchema": js(`{"type":"object","properties":{"image_id":{"type":"string"}}}`),
		"annotations":  map[string]any{"readOnlyHint": false, "destructiveHint": false},
		"_meta":        map[string]any{"batiyao/kind": kind, "batiyao/model": "acme/one", "batiyao/host": "external:acme"}}
}

func withTools(tools ...any) []byte {
	return manifest(func(m map[string]any) { m["tools"] = tools })
}

const picture = `{"prompt":{"type":"string"},"aspect_ratio":{"type":"string","enum":["1:1","16:9","wide"]},"count":{"type":"integer","maximum":2,"default":2},"session_id":{"type":"string"}}`

func TestMarks(t *testing.T) {
	m, err := ParseManifest(withTools(
		tool("make_image", "image.generate", picture),
		tool("edit_image", "image.edit", `{"prompt":{"type":"string"},"image":`+pic+`,"image_2":`+pic+`,"image_id":{"type":"string"}}`),
		tool("write", "text.generate", `{"prompt":{"type":"string"}}`),
		tool("make_film", "video.generate", `{"prompt":{"type":"string"},"duration_s":{"type":"number"},"aspect_ratio":{"type":"string"},"reference_image":`+pic+`}`),
		tool("later", "model.generate", `{}`),
		map[string]any{"name": "chat", "description": "Talks.", "inputSchema": js(`{"type":"object"}`), "annotations": js(`{"readOnlyHint":true,"destructiveHint":false}`)},
	), "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, k := range m.Kinds() {
		got = append(got, k.Kind+" "+k.Tool+" "+k.Host)
	}
	if want := "image.edit edit_image external:acme, image.generate make_image external:acme, text.generate write external:acme, video.generate make_film external:acme"; strings.Join(got, ", ") != want {
		t.Error(got)
	}
	if len(m.Tools) != 6 || m.Tool("later").Unknown != "model.generate" || m.Tool("chat").kind != nil {
		t.Errorf("%+v", m.Tools)
	}
	// What the engine enrols is the capability's own inputs, narrowed to
	// what the tool takes.
	s, _ := spec.Load()
	for _, x := range m.Tools {
		if x.kind == nil {
			continue
		}
		var o struct {
			InputSchema json.RawMessage
		}
		_ = json.Unmarshal(x.offer(), &o)
		if err := s.CheckToolSchema(x.Kind.Kind, o.InputSchema); err != nil {
			t.Error(x.Name, err)
		}
	}
	if c := s.Choices("image.generate", m.Tool("make_image").serves); fmt.Sprint(c) != "map[aspect_ratio:[1:1 16:9]]" {
		t.Error(c)
	}
	film := m.Tool("make_film").serves
	if s.Takes("video.generate", film)[0] != "reference_images" || s.Limits("video.generate", film)["reference_images"] != 1 {
		t.Errorf("%s", film)
	}
	// How much text it takes, as any tool states it (Tool Spec 1.18).
	for most, want := range map[string]int{`,"maxLength":900`: 900, `,"maxLength":4000`: 4000, `,"maxLength":9000`: 5000, ``: 2000} {
		p, err := ParseManifest(withTools(tool("make_image", "image.generate", strings.Replace(picture, `"prompt":{"type":"string"`, `"prompt":{"type":"string"`+most, 1))), "")
		if err != nil {
			t.Fatal(most, err)
		}
		if n := s.TextLimits("image.generate", p.Tool("make_image").serves)["prompt"]; n != want {
			t.Errorf("%s: takes %d, want %d", most, n, want)
		}
	}
	// How long it takes goes on as written (Tool Spec 1.19), also what can't
	// be read: Batiyao's note says why.
	for _, says := range []string{`{"fixed_s":20,"per":{"count":9}}`, `{"fixed_s":"long"}`} {
		x := tool("make_image", "image.generate", picture)
		x["_meta"].(map[string]any)["batiyao/time"] = js(says)
		p, err := ParseManifest(withTools(x), "")
		if err != nil {
			t.Fatal(says, err)
		}
		if got := string(p.Tool("make_image").offer()); !strings.Contains(got, `"batiyao/time":`+says) {
			t.Errorf("offered as %s", got)
		}
	}
	if strings.Contains(string(m.Tool("write").offer()), "batiyao/time") {
		t.Error("a time nobody stated is offered")
	}
	// How much its model reads at once too (1.23), with a prompt as long.
	for _, says := range []string{`{"answer":4096,"window":32768}`, `{"window":"big"}`} {
		x := tool("write", "text.generate", `{"prompt":{"type":"string","maxLength":114688}}`)
		x["_meta"].(map[string]any)[spec.ContextMeta] = js(says)
		p, err := ParseManifest(withTools(x), "")
		if err != nil {
			t.Fatal(says, err)
		}
		if got := string(p.Tool("write").offer()); !strings.Contains(got, `"batiyao/context":`+says) {
			t.Errorf("offered as %s", got)
		}
		if n := s.TextLimits("text.generate", p.Tool("write").serves)["prompt"]; n != 114688 {
			t.Errorf("a prompt of %d", n)
		}
	}
	if strings.Contains(string(m.Tool("write").offer()), spec.ContextMeta) {
		t.Error("a window nobody stated is offered")
	}
	if strings.Contains(string(m.Tool("write").offer()), "session_id") {
		t.Error("the tool's own inputs are offered")
	}
}

func TestMarksRefused(t *testing.T) {
	meta := func(k string, v any) func(map[string]any) {
		return func(x map[string]any) {
			if x["_meta"].(map[string]any)[k] = v; v == nil {
				delete(x["_meta"].(map[string]any), k)
			}
		}
	}
	prop := func(k, v string) func(map[string]any) {
		return func(x map[string]any) {
			p := x["inputSchema"].(map[string]any)["properties"].(map[string]any)
			if delete(p, k); v != "" {
				p[k] = js(v)
			}
		}
	}
	need := func(r ...any) func(map[string]any) {
		return func(x map[string]any) { x["inputSchema"].(map[string]any)["required"] = r }
	}
	for want, edit := range map[string]func(map[string]any){
		"marked as a template":                 meta("batiyao/kind", "template.render"),
		"isn't a capability":                   meta("batiyao/kind", "Pictures!"),
		"names the model":                      meta("batiyao/model", nil),
		"needs a _meta batiyao/host":           meta("batiyao/host", nil),
		"says it runs on this computer":        meta("batiyao/host", "local"),
		"isn't local, remote":                  meta("batiyao/host", "cloud"),
		"needs the provider":                   meta("batiyao/model", "one-2"),
		"must be a list of language codes":     meta("batiyao/languages", "hi"),
		`"english", which isn't a language`:    meta("batiyao/languages", []any{"english"}),
		"without a language in it":             meta("batiyao/languages", []any{}),
		`write ["*"] alone`:                    meta("batiyao/languages", []any{"hi", "*"}),
		"has hin: write hi":                    meta("batiyao/languages", []any{"hin"}),
		"needs aspect_ratio":                   prop("aspect_ratio", ""),
		"so prompt is a string":                prop("prompt", `{"type":"object"}`),
		"so count is an integer":               prop("count", `{"type":"string"}`),
		"at least 100 characters":              prop("prompt", `{"type":"string","maxLength":50}`),
		"so count takes 1":                     prop("count", `{"type":"integer","minimum":2}`),
		"aspect_ratio takes none":              prop("aspect_ratio", `{"type":"string","enum":["wide"]}`),
		"requires session_id":                  need("prompt", "session_id"),
		"requires negative_prompt":             func(x map[string]any) { prop("negative_prompt", `{"type":"string"}`)(x); need("negative_prompt")(x) },
		"some other way than a file":           prop("image", `{"type":"string"}`),
		"the largest size":                     prop("image", `{"type":"string","contentEncoding":"base64"}`),
		"never by path or link":                func(x map[string]any) { prop("image", pic)(x); prop("image_url", `{"type":"string"}`)(x) },
		"the file or its id is enough":         func(x map[string]any) { prop("image", pic)(x); need("image")(x) },
		"declares an outputSchema":             func(x map[string]any) { delete(x, "outputSchema") },
		"has no description":                   func(x map[string]any) { delete(x, "description") },
		"inputSchema of type object":           func(x map[string]any) { x["inputSchema"] = "x" },
		"needs annotations.readOnlyHint":       func(x map[string]any) { delete(x, "annotations") },
		"a name of letters, digits, _ . and -": func(x map[string]any) { x["name"] = "make image" },
	} {
		x := tool("make_image", "image.generate", picture)
		edit(x)
		if _, err := ParseManifest(withTools(x), ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
	}
	x := tool("make_image", "image.generate", picture)
	if _, err := ParseManifest(withTools(x, x), ""); err == nil || !strings.Contains(err.Error(), "two tools") {
		t.Error(err)
	}
	// What it always gets it may require; and with no hosts it runs here.
	need("prompt", "aspect_ratio", "count")(x)
	if _, err := ParseManifest(withTools(x), ""); err != nil {
		t.Error(err)
	}
	meta("batiyao/host", nil)(x)
	m, err := ParseManifest(manifest(func(m map[string]any) {
		m["tools"] = []any{x}
		delete(m, "allowed_hosts")
		delete(m, "host_purposes")
		delete(m, "user_config")
	}), "")
	if err != nil || m.Kinds()[0].Host != "local" {
		t.Error(m, err)
	}
}

func one(t *testing.T, kind, props string) *Tool {
	t.Helper()
	m, err := ParseManifest(withTools(tool("make_it", kind, props)), "")
	if err != nil {
		t.Fatal(err)
	}
	return &m.Tools[0]
}

func TestArguments(t *testing.T) {
	small := `{"data":"` + base64.StdEncoding.EncodeToString([]byte("abcd")) + `","mime_type":"image/png"}`
	large := `{"data":"` + base64.StdEncoding.EncodeToString([]byte("abcde")) + `","mime_type":"image/png"}`
	edit := `{"prompt":{"type":"string","maxLength":100},"image":` + pic + `,"image_2":` + pic + `}`
	for _, c := range []struct{ kind, props, in, want string }{
		{"image.generate", picture, `{"prompt":"a","aspect_ratio":"16:9"}`, `{"prompt":"a","aspect_ratio":"16:9","count":1}`}, // the capability's default, not the tool's
		{"image.generate", picture, `{"prompt":"a","aspect_ratio":"1:1","count":2,"seed":7}`, `{"prompt":"a","aspect_ratio":"1:1","count":2}`},
		{"image.generate", picture, `{"prompt":"a","aspect_ratio":"1:1","count":3}`, "UNSUPPORTED: This plugin doesn't take that count."},
		{"image.generate", picture, `{"prompt":"a","aspect_ratio":"1:1","style":"oil","negative_prompt":"text, people."}`, `{"prompt":"a\n\nLeave out: text, people. Style: oil.","aspect_ratio":"1:1","count":1}`},
		{"image.generate", picture, `{"prompt":"a","aspect_ratio":"9:16"}`, "INVALID_INPUT: This plugin doesn't take that aspect_ratio."},
		{"image.generate", picture, `{"prompt":"a","aspect_ratio":"1:1","session_id":"x"}`, "INVALID_INPUT: image.generate has no input called session_id."},
		{"image.edit", edit, `{"prompt":"a","images":[` + small + `,` + small + `]}`, `{"prompt":"a","image":"YWJjZA==","image_2":"YWJjZA=="}`},
		{"image.edit", edit, `{"prompt":"a","images":[` + small + `,` + small + `,` + small + `]}`, "UNSUPPORTED: This plugin takes at most 2 of images."},
		{"image.edit", edit, `{"prompt":"a","images":[` + large + `]}`, "TOO_LARGE: A plugin takes files of at most 0 MB."},
		{"image.edit", edit, `{"prompt":"a","images":[{"mime_type":"image/png"}]}`, "INVALID_INPUT: A file in the request can't be read."},
		{"image.edit", edit, `{"prompt":"a","images":[` + small + `],"mask":` + small + `}`, "UNSUPPORTED: This plugin doesn't take mask."},
		{"image.edit", edit, `{"prompt":"a","images":[` + small + `],"operation":"change","strength":0.6}`, `{"prompt":"a","image":"YWJjZA=="}`},
		{"image.edit", edit, `{"prompt":"a","images":[` + small + `],"operation":"upscale"}`, "UNSUPPORTED: This plugin doesn't take operation."},
		{"image.edit", edit, `{"prompt":"` + strings.Repeat("a", 101) + `","images":[` + small + `]}`, "UNSUPPORTED: This plugin doesn't take that prompt."},
		{"image.edit", edit, `{"prompt":"a","images":[` + small + `],"operation":"restyle"}`, `{"prompt":"a","image":"YWJjZA=="}`},
		{"image.edit", edit, `{"prompt":"a","images":[` + small + `],"strength":0.9}`, "UNSUPPORTED: This plugin doesn't take strength."},
		{"text.generate", `{"prompt":{"type":"string","maxLength":100}}`, `{"prompt":"a","language":"hi","max_tokens":300}`, `{"prompt":"a\n\nAnswer in Hindi."}`},
		{"text.generate", `{"prompt":{"type":"string","maxLength":100}}`, `{"prompt":"` + strings.Repeat("twenty letters, one ", 5) + `","language":"hi"}`, "UNSUPPORTED: This plugin doesn't take a prompt that long."},
		{"text.generate", `{"prompt":{"type":"string"},"language":{"type":"string"}}`, `{"prompt":"a","language":"hi"}`, `{"prompt":"a","language":"hi"}`},
		{"text.transform", `{"instruction":{"type":"string"},"text":{"type":"string"}}`, `{"instruction":"Shorten it.","text":"b","language":"pt-BR"}`, `{"instruction":"Shorten it.\n\nAnswer in Brazilian Portuguese.","text":"b"}`},
		{"music.generate", `{"prompt":{"type":"string"},"duration_s":{"type":"integer"}}`, `{"prompt":"a","duration_s":30,"instrumental":false,"language":"sr-Latn","bpm":90,"key":"C major","time_signature":"6"}`,
			`{"prompt":"a\n\nTempo: 90 beats per minute. Key: C major. Sing in Serbian (sr-Latn). Time signature: 6/8.","duration_s":30}`},
		{"music.generate", `{"prompt":{"type":"string"},"duration_s":{"type":"integer"}}`, `{"prompt":"a","duration_s":30,"instrumental":true,"language":"xx"}`,
			`{"prompt":"a\n\nInstrumental, with no singing. Sing in the language with the code xx.","duration_s":30}`},
		{"music.generate", `{"prompt":{"type":"string"},"duration_s":{"type":"integer"}}`, `{"prompt":"a","duration_s":30,"lyrics":"la"}`, "UNSUPPORTED: This plugin doesn't take lyrics."},
		{"audio.transcribe", `{"audio":` + pic + `}`, `{"audio":` + small + `,"language":"hi"}`, `{"audio":"YWJjZA=="}`},
		{"audio.separate", `{"audio":` + pic + `,"stems":{"type":"array","items":{"type":"string"}}}`, `{"audio":` + small + `,"stems":["vocals"]}`, `{"audio":"YWJjZA==","stems":["vocals"]}`},
		{"text.transform", `{"instruction":{"type":"string"},"file":` + pic + `,"file_2":` + pic + `}`, `{"instruction":"a","files":[` + small + `]}`, `{"instruction":"a","file":"YWJjZA=="}`},
		{"text.transform", `{"instruction":{"type":"string"}}`, `{"instruction":"a","files":[` + small + `]}`, "UNSUPPORTED: This plugin doesn't take files."},
		{"text.generate", `{"prompt":{"type":["string","null"]}}`, `not json`, "INVALID_INPUT: The request isn't valid."},
	} {
		got, err := one(t, c.kind, c.props).arguments([]byte(c.in), 4)
		if err != nil {
			var no *refusal
			if err.Error() != c.want || !errors.As(err, &no) {
				t.Errorf("%s: %v, want %s", c.in, err, c.want)
			}
			continue
		}
		b, _ := json.Marshal(got)
		if !strings.HasPrefix(c.want, "{") || !reflect.DeepEqual(js(string(b)), js(c.want)) {
			t.Errorf("%s: %s, want %s", c.in, b, c.want)
		}
	}
}

func TestTooMany(t *testing.T) {
	x := one(t, "image.edit", `{"prompt":{"type":"string"},"image":`+pic+`,"image_2":`+pic+`}`)
	for in, want := range map[string]string{
		`{"prompt":"a","images":[{},{}]}`: "", `{"prompt":"a","images":[{},{},{}]}`: "the plugin takes at most 2 of images", `{"prompt":"a"}`: "", `[]`: "",
	} {
		if got := x.TooMany([]byte(in)); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func TestFit(t *testing.T) {
	x := one(t, "image.generate", picture)
	got, out := x.Fit([]byte(`{"prompt":"a","aspect_ratio":"1:1","count":4,"seed":1,"style":"oil"}`))
	if fmt.Sprint(out) != "[count]" || string(got) != `{"aspect_ratio":"1:1","prompt":"a","seed":1,"style":"oil"}` {
		t.Errorf("%s %v", got, out)
	}
	same := []byte(`{"prompt":"a", "aspect_ratio":"9:16"}`) // needed: it is asked, and refuses
	if got, out := x.Fit(same); string(got) != string(same) || out != nil {
		t.Errorf("%s %v", got, out)
	}
}

// A plugin written for phones, asked by the engine: it hears the same
// things, and Batiyao gets what the capability returns.
func TestTranslated(t *testing.T) {
	code := `
const { serve, files, storage } = batiyao.plugin;
let hello;
serve(async (m) => {
  const ok = (result) => ({ jsonrpc: '2.0', id: m.id, result });
  if (m.method === 'initialize') { hello = m.params; return ok({ protocolVersion: m.params.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: 'p', version: '1' } }); }
  if (m.method === 'tools/list') return ok({ tools: [{ name: 'make_image' }, { name: 'write' }, { name: 'make_film' }, { name: 'chat' }, { name: 'secret_extra', _meta: { 'batiyao/kind': 'text.generate', 'batiyao/model': 'x/y', 'batiyao/host': 'remote' } }] });
  if (m.method !== 'tools/call') return null;
  const a = m.params.arguments, link = (uri, mimeType) => ({ type: 'resource_link', uri, mimeType, name: 'n' });
  const png = new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10, 1]), mp4 = new Uint8Array([0, 0, 0, 24, 102, 116, 121, 112, 1]);
  if (m.params.name === 'write') return ok(a.prompt === 'two' ? { content: [{ type: 'text', text: 'said' }], structuredContent: { text: 'plain', job_id: 'j' } } : a.prompt === 'none' ? { content: [] } : { content: [{ type: 'text', text: JSON.stringify([hello.clientInfo, m.params]) }] });
  if (m.params.name === 'make_film') return ok({ content: [link(await files.put(png, { mimeType: 'image/png' }), 'image/png'), { type: 'text', text: 'Here is your film.' }, link(await files.put(mp4, { mimeType: 'video/mp4' }), 'video/mp4')], structuredContent: { video_id: 'v' } });
  switch (a.prompt) {
    case 'job': return ok({ content: [{ type: 'text', text: 'Working on it.' }], structuredContent: { status: 'working', job_id: 'j1' } });
    case 'no': return ok({ isError: true, content: [{ type: 'text', text: 'Not today.' }] });
    case 'refused': return ok({ isError: true, content: [], structuredContent: { code: 'REFUSED_CONTENT', message: 'No.' } });
    case 'odd': return ok({ isError: true, content: [{ type: 'text', text: 'x' }], structuredContent: { code: 'BUSY' } });
  }
  return ok({ content: [{ type: 'text', text: 'Done!' }, { type: 'image', mimeType: 'image/png', data: 'AAAA' }], structuredContent: { image_id: 'i' }, _meta: { 'batiyao/model': { name: 'acme/one', version: '2' }, other: 1 } });
});`
	m, err := ParseManifest(withTools(tool("make_image", "image.generate", picture), tool("write", "text.generate", `{"prompt":{"type":"string"}}`),
		tool("make_film", "video.generate", `{"prompt":{"type":"string"},"duration_s":{"type":"integer"},"aspect_ratio":{"type":"string"}}`),
		tool("make_gone", "image.generate", picture),
		map[string]any{"name": "chat", "description": "Talks.", "inputSchema": js(`{"type":"object"}`), "annotations": js(`{"readOnlyHint":true,"destructiveHint":false}`)}), "")
	if err != nil {
		t.Fatal(err)
	}
	m.Spec = "1.3" // for files
	p := Running{Manifest: m, Files: map[string][]byte{"dist/index.js": []byte(code)}, Agreed: m.Kinds(), Cache: sharedCache}
	c := talk(t, p)
	if _, e := c.ask("initialize", map[string]any{"clientInfo": map[string]string{"name": "batiyao-engine"}}); e != "" {
		t.Fatal(e)
	}
	names := func(c *mcp) string {
		r, e := c.ask("tools/list", map[string]any{})
		if e != "" {
			t.Fatal(e)
		}
		var out []string
		for _, x := range r["tools"].([]any) {
			out = append(out, x.(map[string]any)["name"].(string))
		}
		return strings.Join(out, " ")
	}
	if got := names(c); got != "make_image write make_film" {
		t.Error(got)
	}
	if !strings.Contains(c.log.String(), "make_gone isn't offered: the plugin's tools/list doesn't have it now") {
		t.Error(c.log)
	}
	call := func(name string, args string) string {
		r, e := c.ask("tools/call", map[string]any{"name": name, "arguments": js(args), "_meta": map[string]any{"who": "asked"}})
		if e != "" {
			t.Fatal(e)
		}
		b, _ := json.Marshal(r)
		return string(b)
	}
	if got := call("write", `{"prompt":"hi","seed":1}`); !strings.Contains(got, "INVALID_INPUT") {
		t.Error(got) // text.generate has no seed
	}
	got := call("write", `{"prompt":"hi"}`)
	for _, want := range []string{`\"name\":\"Batiyao\",\"version\":\"2\"`, `\"arguments\":{\"prompt\":\"hi\"}`, `\"progressToken\":\"batiyao-`} {
		if !strings.Contains(got, want) {
			t.Errorf("%s without %s", got, want)
		}
	}
	if strings.Contains(got, "who") {
		t.Error("the engine's own _meta reached it: ", got)
	}
	for args, want := range map[string]string{
		`{"prompt":"two"}`:  `{"content":[{"text":"plain","type":"text"}]}`,
		`{"prompt":"none"}`: `{"content":[{"text":"The plugin answered without any text.","type":"text"}],"isError":true,"structuredContent":{"code":"INTERNAL","message":"The plugin answered without any text."}}`,
	} {
		if got := call("write", args); got != want {
			t.Errorf("%s: %s", args, got)
		}
	}
	for prompt, want := range map[string]string{
		"a":       `{"_meta":{"batiyao/model":{"name":"acme/one","version":"2"}},"content":[{"data":"AAAA","mimeType":"image/png","type":"image"}]}`,
		"job":     `"code":"INTERNAL","message":"The plugin answered before it had made anything`,
		"no":      `"code":"INTERNAL","message":"Not today."`,
		"refused": `"code":"REFUSED_CONTENT","message":"No."`,
		"odd":     `"code":"INTERNAL","message":"x"`,
	} {
		if got := call("make_image", `{"prompt":"`+prompt+`","aspect_ratio":"1:1"}`); !strings.Contains(got, want) {
			t.Errorf("%s: %s", prompt, got)
		}
	}
	// The film, not its poster.
	if got := call("make_film", `{"prompt":"a","duration_s":5,"aspect_ratio":"1:1"}`); !strings.Contains(got, "video/mp4") || strings.Contains(got, "image/png") || strings.Contains(got, "Here is") {
		t.Error(got)
	}
	for _, no := range []string{"chat", "secret_extra", "make_gone_too"} {
		if got := call(no, `{}`); !strings.Contains(got, "no tool "+no) {
			t.Error(got)
		}
	}

	// Only what the person agreed to.
	p.Agreed = p.Agreed[1:2]
	c = talk(t, p)
	if got := names(c); got != "make_image" || !strings.Contains(c.log.String(), "write (text.generate) isn't offered: you haven't agreed to it") {
		t.Error(got, c.log)
	}
	if got := call("write", `{"prompt":"a"}`); !strings.Contains(got, "no tool write") {
		t.Error(got)
	}
	// The person's own use: every tool of the manifest, as it is.
	p.Own = true
	c = talk(t, p)
	if got := names(c); got != "make_image write make_film chat" {
		t.Error(got)
	}
	if got := call("make_image", `{"prompt":"job","session_id":"s"}`); !strings.Contains(got, `"job_id":"j1"`) {
		t.Error(got)
	}
}

// use puts other limits in force until the test ends.
func use(t *testing.T, edit func(*Limits)) {
	was, l := current.Load(), builtIn
	edit(&l)
	current.Store(&l)
	t.Cleanup(func() { current.Store(was) })
}

func TestCallTime(t *testing.T) {
	use(t, func(l *Limits) { l.CallSeconds, l.CallMaxSeconds = 1, 3 })
	js := serving(`
const until = Date.now() + args.ms;
while (Date.now() < until) {
  await new Promise((r) => setTimeout(r, 100));
  if (args.says) batiyao.plugin.notify({ jsonrpc: '2.0', method: 'notifications/progress', params: { progressToken: args.says === 'right' ? m.params._meta.progressToken : args.says, progress: 1 } });
}
return 'done';`)
	for _, c := range []struct {
		ms          int
		says, spec  string
		want        string
		least, most time.Duration
	}{
		{300, "", "1.3", "done", 0, time.Second},
		{1800, "", "1.3", "It took too long.", 900 * time.Millisecond, 1700 * time.Millisecond},
		{1800, "right", "1.3", "done", 1800 * time.Millisecond, 2900 * time.Millisecond},
		{1800, "wrong", "1.3", "It took too long.", 900 * time.Millisecond, 1700 * time.Millisecond},
		{9000, "right", "1.3", "It took too long.", 2900 * time.Millisecond, 4 * time.Second},
	} {
		t.Run(fmt.Sprint(c.ms, c.says), func(t *testing.T) {
			p := testPlugin(js)
			p.Manifest.Spec = c.spec
			r := running(t, p)
			t0 := time.Now()
			got := words(r.tool(t, map[string]any{"ms": c.ms, "says": c.says}))
			if d := time.Since(t0); got != c.want || d < c.least || d > c.most {
				t.Errorf("%s after %s", got, d)
			}
		})
	}
}

func TestLimits(t *testing.T) {
	was := current.Load()
	defer current.Store(was)
	home := t.TempDir()
	if KeepLimits(home, []byte(`{"error":"no"}`)) || KeepLimits(home, []byte(`nonsense`)) {
		t.Error("kept what isn't limits")
	}
	if !KeepLimits(home, []byte(`{"plugin_call_seconds":90,"plugin_storage_max_bytes":0,"plugin_files_max_bytes":99999999999,"plugin_ws_concurrent":"8","new_one":5}`)) {
		t.Fatal("not kept")
	}
	current.Store(nil)
	if limits() != builtIn {
		t.Error("not the built-in ones")
	}
	UseLimits(home)
	want := builtIn
	want.CallSeconds = 90
	if limits() != want {
		t.Errorf("%+v", limits())
	}
}

// Tool Spec 1.22: music.accompany's second sound. A plugin's tool that does
// only the tune says so in reference_use's enum, as any tool does.
func TestSecondSound(t *testing.T) {
	const sound = `{"type":"string","contentEncoding":"base64","description":"An MP3, M4A or WAV, at most 8 MB."}`
	band := func(more string) *Tool {
		t.Helper()
		m, err := ParseManifest(withTools(tool("play_band", "music.accompany", `{"prompt":{"type":"string"},"track":`+sound+`,"instruments":{"type":"array","items":{"type":"string"}}`+more+`}`)), "")
		if err != nil {
			t.Fatal(err)
		}
		return m.Tool("play_band")
	}
	s, _ := spec.Load()
	asked := func(use string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"prompt": "soft", "instruments": []string{"drums"}, "track": map[string]any{"data": "AAAA", "mime_type": "audio/mp4"},
			"reference": map[string]any{"data": "BBBB", "mime_type": "audio/mp4", "name": "hum.m4a"}, "reference_use": use})
		return b
	}
	tune := band(`,"reference":` + sound + `,"reference_use":{"type":"string","enum":["melody"]}`)
	if got := fmt.Sprint(s.Takes("music.accompany", tune.serves), s.Choices("music.accompany", tune.serves)); got != "[reference reference_use] map[reference_use:[melody]]" {
		t.Error(got)
	}
	args, err := tune.arguments(asked("melody"), 8<<20)
	if err != nil || args["reference"] != "BBBB" || args["reference_use"] != "melody" || args["track"] != "AAAA" {
		t.Errorf("%v, %v", args, err)
	}
	var no *refusal
	if _, err := tune.arguments(asked("style"), 8<<20); !errors.As(err, &no) || no.code != "INVALID_INPUT" {
		t.Errorf("a use it doesn't list: %v", err)
	}
	// One that lists neither is offered without them, and never leaves a
	// second sound out in silence.
	plain := band("")
	if got := s.Takes("music.accompany", plain.serves); len(got) != 0 {
		t.Error(got)
	}
	if _, err := plain.arguments(asked("melody"), 8<<20); !errors.As(err, &no) || no.code != "UNSUPPORTED" {
		t.Errorf("a second sound to a tool without one: %v", err)
	}
	// One that lists only one of the two stays a tool, and gets a note.
	one := band(`,"reference":` + sound)
	notes := s.ListingNotes("", []spec.ListedTool{{Name: "p/play_band", Kind: "music.accompany", Model: "acme/one", InputSchema: one.serves}})
	if len(notes) != 1 || notes[0].Code != spec.NoteInputAlone {
		t.Errorf("%+v", notes)
	}
}
