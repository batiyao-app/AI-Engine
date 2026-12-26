package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// selfCheck is Batiyao's own plugin that tries everything the plugin page
// promises (github.com/batiyao-app/plugin-sample, tag self-check-1.0.0). It
// passes the same way on phones.
func selfCheck(t *testing.T) Running {
	t.Helper()
	dir := filepath.Join("testdata", "self-check")
	raw, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseManifest(raw, "")
	if err != nil {
		t.Fatal(err)
	}
	p := Running{Manifest: m, Files: map[string][]byte{}, Agreed: m.Kinds(), Data: t.TempDir(), Cache: sharedCache, Own: true}
	for _, f := range m.Files {
		if p.Files[f], err = os.ReadFile(filepath.Join(dir, f)); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// With BATIYAO_TEST_NETWORK set it also reaches the one real site it checks.
func TestSelfCheck(t *testing.T) {
	network := os.Getenv("BATIYAO_TEST_NETWORK") != ""
	want := "26 of 26 passed."
	if network {
		want = "31 of 31 passed."
	}
	r := running(t, selfCheck(t))
	if got := words(r.callTool(t, "self_check", map[string]any{"network": network})); !strings.Contains(got, want) {
		t.Error(got)
	}
}

// What a plugin finds is what its spec version has, as on phones.
func TestBySpec(t *testing.T) {
	for spec, want := range map[string]string{
		"1.0": "config serve undefined",
		"1.1": "config notify serve storage function",
		"1.2": "config notify serve signIn signOut signedIn storage function",
		"1.3": "config files notify serve signIn signOut signedIn storage function",
	} {
		p := testPlugin(serving(`return Object.keys(batiyao.plugin).sort().join(' ') + ' ' + typeof WebSocket;`))
		p.Manifest.Spec = spec
		if got := words(running(t, p).tool(t, nil)); got != want {
			t.Errorf("%s: %s", spec, got)
		}
	}
}

// The cases in testdata/webassembly.js say the same here as in Node, whether
// the engine compiles modules or, where it can't, runs them step by step.
func TestWebAssembly(t *testing.T) {
	code, err := os.ReadFile("testdata/webassembly.js")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("testdata/webassembly.json")
	if err != nil {
		t.Fatal(err)
	}
	var want, got map[string]string
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	for _, slow := range []bool{false, true} {
		if slow && raceBuild {
			continue // over a plugin's minute
		}
		p := testPlugin("const all = " + string(code) + "\n" + serving(`return JSON.stringify(await all());`))
		p.slow = slow
		got = nil
		if s := words(running(t, p).tool(t, nil)); json.Unmarshal([]byte(s), &got) != nil {
			t.Fatal(s)
		}
		for k := range want {
			if got[k] == want[k] {
				continue
			}
			g, w := strings.Split(got[k], " | "), strings.Split(want[k], " | ")
			for i := range max(len(g), len(w)) {
				if i >= len(g) || i >= len(w) || g[i] != w[i] {
					t.Errorf("slow %v, %s, number %d:\n%s\nNode says\n%s", slow, k, i, strings.Join(g[min(i, len(g)):], " | "), strings.Join(w[min(i, len(w)):], " | "))
					break
				}
			}
		}
	}
}

// (module (memory (export "m") 1) (func (export "f") (param i32) (result i32) (memory.grow (local.get 0))))
const growing = `new Uint8Array([0, 97, 115, 109, 1, 0, 0, 0, 1, 6, 1, 96, 1, 127, 1, 127, 3, 2, 1, 0, 5, 3, 1, 0, 1, 7, 9, 2, 1, 109, 2, 0, 1, 102, 0, 0, 10, 8, 1, 6, 0, 32, 0, 64, 0, 11])`

// What a module can take is a plugin's share, and going over it leaves the
// plugin whole.
func TestWebAssemblyLimits(t *testing.T) {
	p := testPlugin(serving(`
const say = (f) => { try { return f(); } catch (e) { return '! ' + e.name; } };
const grow = () => new WebAssembly.Instance(new WebAssembly.Module(` + growing + `)).exports;
if (args.what === 'grow') {
  const e = grow(); let n = 1;
  new Uint8Array(e.m.buffer).fill(7);
  while (e.f(16) !== -1) n += 16;
  const b = new Uint8Array(e.m.buffer);
  return [n > 500 && n < 2048, e.m.buffer.byteLength === n * 65536, b[65535], b[65536], b.at(-1), say(() => e.m.grow(2000)), e.m.buffer.byteLength === n * 65536].join();
}
if (args.what === 'many') { let n = 0; const keep = []; try { for (;;) { keep.push(new WebAssembly.Memory({ initial: 160 })); n++; } } catch (e) { return e.name + ' ' + (n > 3 && n < 13); } }
if (args.what === 'big') return [say(() => new WebAssembly.Memory({ initial: 40000 })), say(() => new WebAssembly.Table({ element: 'anyfunc', initial: 1e9 })), grow().f(0), say(() => { for (;;) new WebAssembly.Table({ element: 'externref', initial: 1e6 }); })].join();
if (args.what === 'code') {
  // One module after another, each with other words in a part nothing reads.
  const m = [...` + growing + `], part = new Uint8Array(m.length + 5 + (8 << 20)); part.set(m); part.set([0, 128, 128, 128, 4, 1], m.length);
  let n = 0;
  return say(() => { for (;; n++) { part[m.length + 100] = n; new WebAssembly.Module(part); } }) + ' ' + n;
}
if (args.what === 'mine') {
  const b = grow().m.buffer, own = new ArrayBuffer(8);
  return [say(() => b.transfer()), say(() => b.transferToFixedLength(3)), say(() => ArrayBuffer.prototype.transfer.call(b)), b.byteLength, own.transfer(4).byteLength, own.byteLength].join();
}
if (args.what === 'fetched') {
  const r = await Promise.all([WebAssembly.instantiateStreaming(fetch('own.wasm'), { env: { call() {} } }), WebAssembly.compileStreaming(fetch('own.wasm')), WebAssembly.compileStreaming(fetch('a.js')).catch((e) => e.name), WebAssembly.compileStreaming(fetch('none.wasm')).catch((e) => e.name)]);
  return [Object.keys(r[0]).join('+'), String(r[1]), r[2], r[3]].join();
}
if (args.what === 'broken') {
  // Any change to a module: one that can be read, or a CompileError.
  const seen = {}, list = [` + growing + `, new Uint8Array(await (await fetch('own.wasm')).arrayBuffer())];
  let x = 12345;
  const next = (n) => { x = Math.imul(x, 1103515245) + 12345 >>> 0; return (x >>> 8) % n; };
  for (let i = 0; i < 1500; i++) {
    let b = list[i % 2].slice();
    for (let k = next(3); k >= 0; k--) b[next(b.length)] = next(256);
    if (i % 5 === 0) b = b.slice(0, next(b.length));
    let k = 'module';
    try { const m = new WebAssembly.Module(b); if (!WebAssembly.Module.imports(m).length) try { new WebAssembly.Instance(m); } catch (e) { k = 'instance ' + e.name; } } catch (e) { k = e.name; }
    seen[k] = (seen[k] ?? 0) + 1;
  }
  return Object.keys(seen).filter((k) => !/^instance (Range|Runtime|Link)Error$/.test(k)).sort().join();
}
return 'fine';`))
	own, err := os.ReadFile("testdata/self-check/dist/more.wasm")
	if err != nil {
		t.Fatal(err)
	}
	p.memory, p.Compiled = 128<<20, t.TempDir()
	p.Files["own.wasm"], p.Manifest.Files = own, []string{"a.js", "own.wasm"}
	for what, want := range map[string]string{
		"grow": "true,true,7,0,0,! RangeError,true", "many": "RangeError true", "big": "! RangeError,! RangeError,1,! RangeError", "code": "! RangeError 7",
		"fetched": "module+instance,[object WebAssembly.Module],TypeError,TypeError",
		"mine":    "! TypeError,! TypeError,! TypeError,65536,4,0", "broken": "CompileError,module", "": "fine",
	} {
		r := running(t, p)
		for _, w := range []string{what, ""} {
			if got := words(r.tool(t, map[string]any{"what": w})); got != map[string]string{what: want, "": "fine"}[w] {
				t.Errorf("%s, then %q: %s\nwant %s", what, w, got, want)
			}
		}
		if n := r.vm.mod.Memory().Size(); n > 128<<20 {
			t.Errorf("%s took %d MB", what, n>>20)
		}
	}
	// The plugin's own file is kept compiled for the next time, and none of
	// what it made on the way.
	n := 0
	_ = filepath.Walk(p.Compiled, func(_ string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			n++
		}
		return nil
	})
	if n != 1 {
		t.Errorf("%d files are kept", n)
	}
}
