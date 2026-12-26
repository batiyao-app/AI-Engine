package plugin

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "adapter" { // a plugin in a process of its own
		_ = Command(context.Background(), os.Args[3:], os.Stdin, os.Stdout, os.Stderr)
		return
	}
	dir, _ := os.MkdirTemp("", "batiyao-plugin-test-")
	sharedCache = dir // QuickJS is compiled once for all the tests
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

var sharedCache string

// Every name a plugin finds. A new one here is a decision, not an accident.
const names = `AbortController AbortSignal AggregateError Array ArrayBuffer AsyncDisposableStack BigInt BigInt64Array BigUint64Array Blob Boolean CloseEvent CryptoKey DOMException DataView Date DisposableStack Error ErrorEvent EvalError Event EventTarget File FinalizationRegistry Float16Array Float32Array Float64Array FormData Function Headers Infinity Int16Array Int32Array Int8Array InternalError Iterator JSON Map Math MessageEvent NaN Number Object Promise Proxy RangeError ReadableStream ReferenceError Reflect RegExp Request Response Set String SuppressedError Symbol SyntaxError TextDecoder TextEncoder TypeError URIError URL URLSearchParams Uint16Array Uint32Array Uint8Array Uint8ClampedArray WeakMap WeakRef WeakSet WebAssembly WebSocket atob batiyao btoa clearInterval clearTimeout console crypto decodeURI decodeURIComponent encodeURI encodeURIComponent escape eval fetch globalThis isFinite isNaN parseFloat parseInt performance queueMicrotask self setInterval setTimeout structuredClone undefined unescape`

// A plugin's code reaches no file, program, environment or module, and runs
// no code but its own files.
func TestNoWayOut(t *testing.T) {
	r := running(t, testPlugin(serving(`
const say = async (f) => { try { return 'got ' + await f(); } catch (e) { return e.name; } };
switch (args.what) {
  case 'names': return Object.getOwnPropertyNames(globalThis).filter((n) => n !== 'hex').sort().join(' ');
  case 'import': return say(() => import(args.name));
  case 'eval': return say(() => (0, eval)('1'));
  case 'direct': return say(() => eval('1'));
  case 'function': return say(() => new Function('return 1')());
  case 'constructor': return say(() => (function () {}).constructor('return 1')());
  case 'async': return say(() => (async () => {}).constructor('return 1')());
  case 'generator': return say(() => Reflect.construct((function* () {}).constructor, ['1']));
  case 'proto': return say(() => Object.getPrototypeOf(async function* () {}).constructor('1'));
  case 'timer': return say(() => setTimeout('1', 1));
  case 'replace': batiyao.plugin.serve = 1; return Object.isFrozen(batiyao) && Object.isFrozen(batiyao.plugin) && typeof batiyao.plugin.serve;
}`)))
	want := func(what, name, answer string) {
		t.Helper()
		if got := words(r.tool(t, map[string]any{"what": what, "name": name})); got != answer {
			t.Errorf("%s %s: %s\nwant %s", what, name, got, answer)
		}
	}
	want("names", "", names)
	for _, m := range []string{"std", "qjs:std", "os", "qjs:os", "bjson", "qjs:bjson", "./a.js", "/etc/passwd", "file:///etc/passwd", "https://example.com/x.js", "batiyao", "node:fs"} {
		want("import", m, "ReferenceError")
	}
	for _, w := range []string{"eval", "direct", "function", "constructor", "async", "generator", "proto"} {
		want(w, "", "EvalError")
	}
	want("timer", "", "TypeError")
	want("replace", "", "function")
}

// What is around the sandbox stays outside, even for code that finds
// QuickJS's own modules: it runs without files, environment or clock to
// wait on.
func TestSandboxHasNothing(t *testing.T) {
	v, err := newVM(context.Background(), vmOptions{Memory: 256 << 20, CacheDir: sharedCache})
	if err != nil {
		t.Fatal(err)
	}
	defer v.close()
	if _, err := v.evalAs(`import * as s from 'qjs:std'`, "x", 1); err == nil {
		t.Error("qjs:std is there")
	}
	for _, m := range []string{"js_init_module_std", "js_init_module_os"} {
		v.fn[m] = &pooled{mod: v.mod, name: m, size: 8}
		n, _ := v.put([]byte("test-" + m))
		if x, err := v.call(m, v.js, n); err != nil || x == 0 {
			t.Fatal(m, err)
		}
	}
	if _, err := v.evalAs(`import * as s from 'test-js_init_module_std'; import * as o from 'test-js_init_module_os'; globalThis.s = s; globalThis.o = o;`, "x", 1); err != nil {
		t.Fatal(err)
	}
	_, _ = v.run()
	says := func(src string) string {
		x, err := v.eval(src, "x")
		if err != nil {
			return "! " + err.Error()
		}
		s, _ := v.text(x)
		return s
	}
	home, _ := os.UserHomeDir()
	for _, c := range [][2]string{
		{`String(s.loadFile('/etc/hosts')) + s.loadFile('/etc/passwd') + s.open('/etc/hosts', 'r')`, "nullnullnull"},
		{`JSON.stringify(o.readdir('/')) + JSON.stringify(o.readdir('.')) + o.open('/etc/hosts', 0)`, "[[],44][[],44]-44"},
		{`JSON.stringify(o.stat('` + strings.ReplaceAll(home, `\`, "/") + `'))`, "[null,44]"},
		{`String(s.open('/tmp/batiyao-plugin-test', 'w')) + o.mkdir('/tmp/batiyao-plugin-test')`, "null-44"},
		{`typeof o.exec + typeof s.popen + typeof s.urlGet + typeof o.Worker + JSON.stringify(s.getenviron())`, "undefinedundefinedundefinedundefined{}"},
	} {
		if got := says(c[0]); got != c[1] {
			t.Errorf("%s: %s, want %s", c[0], got, c[1])
		}
	}
}

// A plugin that takes all the memory, or recurses for ever, ends itself.
func TestLimitsInside(t *testing.T) {
	p := testPlugin(serving(`
if (args.what === 'deep') { const f = () => f(); return f(); }
if (args.what === 'memory') { const a = []; for (;;) a.push(new Uint8Array(1 << 20).fill(1)); }
return 'fine';`))
	p.memory = 128 << 20
	r := running(t, p)
	if got := words(r.tool(t, map[string]any{"what": "deep"})); !strings.Contains(got, "RangeError") {
		t.Error("deep:", got)
	}
	if got := words(r.tool(t, map[string]any{})); got != "fine" {
		t.Error("after deep:", got)
	}
	got := r.tool(t, map[string]any{"what": "memory"})
	if s := words(got); !strings.Contains(s, "memory") {
		t.Error("memory:", s)
	}
	if n := r.vm.mod.Memory().Size(); n > 128<<20 {
		t.Errorf("it took %d MB", n>>20)
	}
}

func TestEntryProblems(t *testing.T) {
	for _, c := range []struct{ js, want string }{
		{"let x = ;", "SyntaxError"},
		{"throw new Error('not today')", "not today"},
		{"new WebAssembly.Module(new Uint8Array(8))", "CompileError"},
		{"import x from './y.js'", "SyntaxError"},
	} {
		_, err := start(context.Background(), testPlugin(c.js))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %s", c.js, err, c.want)
		}
	}
	v, err := newVM(context.Background(), vmOptions{Memory: 1 << 30, CacheDir: sharedCache})
	if err != nil {
		t.Fatal(err)
	}
	defer v.close()
	if _, err := v.eval("for (const a = [];;) a.push(new Uint8Array(1 << 24))", "x"); !errors.Is(err, errNoMemory) {
		t.Errorf("%v", err)
	}
}

func TestUTF8(t *testing.T) {
	for _, c := range [][2]string{{"a\xffb", "a\uFFFDb"}, {"\xe2\x82", "\uFFFD"}, {"\xe2\x82a", "\uFFFDa"}, {"\xf0\x9f\x98\xc0", "\uFFFD\uFFFD"}, {"\xed\xa0\x80", "\uFFFD\uFFFD\uFFFD"}, {"\xc0\x80", "\uFFFD\uFFFD"}} {
		if got := string(validUTF8([]byte(c[0]))); got != c[1] {
			t.Errorf("%x: %q, want %q", c[0], got, c[1])
		}
	}
}

// Every message a hostile plugin could send is only read as data.
func TestHostileMessages(t *testing.T) {
	r := running(t, testPlugin(serving(`return 'ok'`)))
	for _, m := range []string{`null`, `[]`, `{"t":5}`, `{"t":"fetch"}`, `{"t":"fetch","id":"x"}`, `{"t":"ws","id":1}`, `{"t":"wssend","id":9}`, `{"t":"wsclose","id":9}`, `{"t":"answer","id":999}`,
		`{"t":"crypto","op":"sign","key":-1}`, `{"t":"crypto","op":"digest","alg":{"name":"SHA-256"},"parts":[-5,99999999]}`, `{"t":"crypto","op":"export","key":1}`,
		`{"t":"storage","op":"set"}`, `{"t":"fclose","f":1}`, `{"t":"fwrite","f":-1}`, `{"t":"fopen","mimeType":"image/png"}`, `{"t":"timer","ms":1e300,"id":3}`, `{"t":"timer","ms":-1}`, `{"t":"clear","id":77}`, `{"t":"notify"}`, `{"t":"log"}`, `{"t":"abort","id":4}`} {
		r.tell(message{run: func() { r.handle(context.Background(), message{json: []byte(m)}) }})
	}
	if got := words(r.tool(t, map[string]any{})); got != "ok" {
		t.Error(got)
	}
	time.Sleep(20 * time.Millisecond)
	if !slices.Equal([]string{words(r.tool(t, map[string]any{}))}, []string{"ok"}) {
		t.Error("it stopped")
	}
}
