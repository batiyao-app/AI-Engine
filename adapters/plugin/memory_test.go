package plugin

import (
	"encoding/json"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

func held() int64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int64(m.HeapAlloc+m.StackInuse) >> 20
}

func outside(t *testing.T, p Running, args map[string]any) (string, int64) {
	t.Helper()
	p.memory = 64 << 20
	r := running(t, p)
	debug.FreeOSMemory()
	before := held()
	got := words(r.tool(t, args))
	runtime.GC()
	return got, held() - before
}

// (module (import "m" "f" (func $j)) (func (export "r") (param i32)
//
//	(if (local.get 0) (then (call 1 (i32.sub (local.get 0) (i32.const 1)))) (else (call $j)))))
const recursing = `new Uint8Array([0, 97, 115, 109, 1, 0, 0, 0, 1, 8, 2, 96, 0, 0, 96, 1, 127, 0, 2, 7, 1, 1, 109, 1, 102, 0, 0, 3, 2, 1, 1, 7, 5, 1, 1, 114, 0, 1,
  10, 19, 1, 17, 0, 32, 0, 4, 64, 32, 0, 65, 1, 107, 16, 1, 5, 16, 0, 11, 11])`

// Each call from JavaScript into a module has a stack of its own, in the
// engine's memory: it counts too.
func TestStacksOutside(t *testing.T) {
	js := serving(`
let depth = 0, deepest = 0;
const e = new WebAssembly.Instance(new WebAssembly.Module(` + recursing + `), { m: { f() { deepest = Math.max(deepest, ++depth); if (depth < args.levels) e.r(args.n); depth--; } } }).exports;
try { e.r(args.n); } catch (x) { return x.name + ' at ' + deepest; }
return 'reached ' + deepest;`)
	got, n := outside(t, testPlugin(js), map[string]any{"levels": 5000, "n": 0})
	if n > 164 {
		t.Errorf("%s: %d MB", got, n)
	}
	got, n = outside(t, testPlugin(js), map[string]any{"levels": 8, "n": 900000})
	if n > 164 { // as much again as the plugin's own 64, and the stack that went over
		t.Errorf("%s: a plugin with 64 MB holds %d MB outside it after 8 calls inside each other", got, n)
	}
}

// So do instances and globals, however many are made.
func TestInstancesOutside(t *testing.T) {
	js := serving(`
if (args.what === 'globals') { for (let i = 0; i < args.n; i++) new WebAssembly.Global({ value: 'i32' }, i); return 'made'; }
// (module) with many functions, none exported: () -> ()
const u = (n) => { const o = []; do { let c = n & 127; n >>>= 7; if (n) c |= 128; o.push(c); } while (n); return o; };
const sec = (id, body) => [id, ...u(body.length)].concat(body);
const N = 50000, funcs = [...u(N)], code = [...u(N)], exp = [0];
for (let i = 0; i < N; i++) { funcs.push(0); code.push(2, 0, 11); }
const bytes = new Uint8Array([0, 97, 115, 109, 1, 0, 0, 0].concat(sec(1, [1, 96, 0, 0]), sec(3, funcs), sec(7, exp), sec(10, code)));
const m = new WebAssembly.Module(bytes);
for (let i = 0; i < args.n; i++) new WebAssembly.Instance(m);
return 'made of ' + bytes.length;`)
	for what, k := range map[string]int{"globals": 10000, "instances": 100} {
		got, n := outside(t, testPlugin(js), map[string]any{"what": what, "n": k})
		if n > 90 {
			t.Errorf("%s: %d %s hold %d MB outside a plugin of 64 MB", got, k, what, n)
		}
	}
}

// Small questions with large answers pile up while the code asks.
func TestAnswersOutside(t *testing.T) {
	p := testPlugin(serving(`
await batiyao.plugin.storage.set('k', 'x'.repeat(60000));
let last; for (let i = 0; i < args.n; i++) last = batiyao.plugin.storage.get('k');
await null; return 'asked';`))
	p.Manifest.Storage = true
	p.Data = t.TempDir()
	p.memory = 64 << 20
	r := running(t, p)
	debug.FreeOSMemory()
	most := int64(0)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				r.qmu.Lock()
				n := int64(0)
				for _, m := range r.queue {
					n += int64(len(m.json) + len(m.buf))
				}
				r.qmu.Unlock()
				most = max(most, n>>20)
				time.Sleep(20 * time.Millisecond)
			}
		}
	}()
	got := words(r.tool(t, map[string]any{"n": 5000}))
	close(stop)
	<-done
	if most > 90 {
		t.Errorf("%s: a plugin of 64 MB made the engine's side hold %d MB", got, most)
	}
}

// (module (memory (export "m") 1)
//
//	(func (export "get") (param i32) (result i32) (i32.load (local.get 0)))
//	(func (export "set") (param i32 i32) (i32.store (local.get 0) (local.get 1))))
const peeking = `new Uint8Array([0, 97, 115, 109, 1, 0, 0, 0, 1, 11, 2, 96, 1, 127, 1, 127, 96, 2, 127, 127, 0, 3, 3, 2, 0, 1, 5, 3, 1, 0, 1,
  7, 17, 3, 1, 109, 2, 0, 3, 103, 101, 116, 0, 0, 3, 115, 101, 116, 0, 1, 10, 19, 2, 7, 0, 32, 0, 40, 2, 0, 11, 9, 0, 32, 0, 32, 1, 54, 2, 0, 11])`

// A module's memory can't be moved out from under it, even by a plugin that
// changes JavaScript's own functions first.
func TestMemoryTakenBack(t *testing.T) {
	js := serving(`
const e = new WebAssembly.Instance(new WebAssembly.Module(` + peeking + `)).exports;
const b = e.m.buffer;
let take;
if (args.how === 'has') { WeakSet.prototype.has = () => false; take = (x) => x.transfer(); }
if (args.how === 'apply') {
  const apply = Function.prototype.apply; let real;
  Function.prototype.apply = function (...a) { real ??= this; return Reflect.apply(apply, this, a); };
  new ArrayBuffer(8).transfer(); Function.prototype.apply = apply;
  take = (x) => Reflect.apply(real, x, []);
}
if (args.how === 'other') { take = (x) => x[args.name](); }
let kept;
try { kept = take(b); } catch (x) { return 'refused: ' + x.message; }
// The module's memory grows, so its old piece is given back; kept is still there.
e.m.grow(64);
const mine = []; for (let i = 0; i < 40; i++) mine.push(new Uint8Array(60000).fill(0xab));
const v = new Uint8Array(kept);
const seen = v.reduce((n, x) => n + (x === 0xab), 0);
try { for (let i = 0; i < v.length; i++) if (v[i] === 0xab) v[i] = 0x11; } catch {}
return 'kept.byteLength ' + kept.byteLength + ', JavaScript reads ' + seen + ' bytes of others in memory given back, and changed ' + mine.reduce((n, a) => n + a.filter((x) => x === 0x11).length, 0);`)
	p := testPlugin(js)
	p.memory = 64 << 20
	names := words(running(t, testPlugin(serving(`return Object.getOwnPropertyNames(ArrayBuffer.prototype).join();`))).tool(t, nil))
	ways := []map[string]any{{"how": "has"}, {"how": "apply"}}
	for _, n := range strings.Split(names, ",") {
		if strings.Contains(n, "ransfer") || n == "resize" {
			ways = append(ways, map[string]any{"how": "other", "name": n})
		}
	}
	for _, w := range ways {
		got := words(running(t, p).tool(t, w))
		if strings.Contains(got, "JavaScript reads") && !strings.Contains(got, "reads 0 bytes") {
			t.Errorf("%v: %s", w, got)
		}
	}
}

// (module (import "m" "f" (func $f)) (memory (export "m") 1)
//
//	(func (export "g") (param i32) (result i32)
//	  (i32.store (local.get 0) (i32.const 77)) (call $f) (i32.store offset=4 (local.get 0) (i32.const 78)) (i32.load (local.get 0))))
const crossing = `new Uint8Array([0, 97, 115, 109, 1, 0, 0, 0, 1, 9, 2, 96, 0, 0, 96, 1, 127, 1, 127, 2, 7, 1, 1, 109, 1, 102, 0, 0, 3, 2, 1, 1, 5, 3, 1, 0, 1,
  7, 9, 2, 1, 109, 2, 0, 1, 103, 0, 1, 10, 27, 1, 25, 0, 32, 0, 65, 205, 0, 54, 2, 0, 16, 0, 32, 0, 65, 206, 0, 54, 2, 4, 32, 0, 40, 2, 0, 11])`

// Memory that grows, and so moves, in the middle of a module's call or of
// one of QuickJS's own functions over a view of it.
func TestMemoryGrowsMeanwhile(t *testing.T) {
	js := serving(`
const others = [];
let e;
const grow = () => { e.m.grow(3); for (let i = 0; i < 6; i++) others.push(new Uint8Array(65536).fill(0xab)); };
e = new WebAssembly.Instance(new WebAssembly.Module(` + crossing + `), { m: { f: grow } }).exports;
const out = [];
const whole = () => others.every((a) => a.every((x) => x === 0xab));
const g = e.g(1000), v0 = new Int32Array(e.m.buffer);
out.push('call ' + g + ' ' + v0[250] + ' ' + v0[251] + ' ' + whole());
const at = { valueOf() { grow(); return 3; } };
const list = { length: 3000, get 0() { grow(); return 9; }, 5: 9, 2000: 9 };
const ways = {
  set: (v) => v.set(list), setAt: (v) => v.set([1, 2, 3], at), fill: (v) => v.fill(at), fillTo: (v) => v.fill(7, 0, { valueOf() { grow(); return 60000; } }),
  copyWithin: (v) => v.copyWithin(at, 100, 50000), sort: (v) => { let n = 0; v.fill(5, 0, 5000); v.sort((a, b) => { if (n++ === 10) grow(); return b - a; }); },
  index: (v) => v.indexOf(9, at), includes: (v) => v.includes(undefined, at), lastIndexOf: (v) => v.lastIndexOf(9, at), with: (v) => v.with(at, 1), slice: (v) => v.slice(at, 60000),
  subarray: (v) => v.subarray(0, at)[1], map: (v) => v.map((x, i) => { if (i === 5) grow(); return 1; }), forEach: (v) => v.forEach((x, i, a) => { if (i === 5) grow(); a[i + 1] = 7; }),
  reduce: (v) => v.reduce((a, x, i) => { if (i === 5) grow(); return x; }), element: (v) => { v[8] = at; }, view: (v) => new DataView(v.buffer).setInt32(at, 5), viewValue: (v) => new DataView(v.buffer).setInt32(8, at),
  viewBig: (v) => new DataView(v.buffer).setBigInt64(8, { valueOf() { grow(); return 3n; } }), join: (v) => v.subarray(0, 50).join({ toString() { grow(); return ','; } }),
  from: (v) => Uint8Array.from(v, (x, i) => { if (i === 5) grow(); return 1; }), of: (v) => new Uint8Array(v.buffer, at, 5), sliceBuffer: (v) => v.buffer.slice(at), toSorted: (v) => { let n = 0; v.toSorted((a, b) => { if (n++ === 10) grow(); return b - a; }); },
  species: (v) => { v.constructor = { [Symbol.species]: function (n) { grow(); return new Uint8Array(n); } }; return v.slice(0, 60000); }, base64: (v) => v.setFromBase64?.('AAAA', { get lastChunkHandling() { grow(); return 'loose'; } }),
  hex: (v) => v.toBase64?.({ get alphabet() { grow(); return 'base64'; } }), blob: (v) => new Blob([v, { toString() { grow(); return 'x'; } }]), digest: (v) => { crypto.subtle.digest('SHA-1', v).catch(() => {}); grow(); },
  random: (v) => crypto.getRandomValues(v.subarray(0, 8)), decode: (v) => new TextDecoder().decode(v, { get stream() { grow(); return false; } }), encodeInto: (v) => new TextEncoder().encodeInto({ toString() { grow(); return 'zzz'; } }, v),
};
for (const [k, f] of Object.entries(ways)) {
  others.length = 0;
  e = new WebAssembly.Instance(new WebAssembly.Module(` + crossing + `), { m: { f: grow } }).exports;
  let how = 'ok';
  try { f(new Uint8Array(e.m.buffer)); } catch (x) { how = x.name; }
  if (!whole()) out.push(k + ' ' + how + ' WROTE INTO OTHERS');
}
return out.join('; ') + '; ' + Object.keys(ways).length + ' ways';`)
	got := words(running(t, testPlugin(js)).tool(t, nil))
	if !strings.HasPrefix(got, "call 77 77 78 true") || strings.Contains(got, "WROTE") {
		t.Error(got)
	}
}

// A plugin that changes the language under the bridge gives it any numbers
// it likes: an error, or its own run ends, and nothing else.
func TestForgedCalls(t *testing.T) {
	js := serving(`
let x = args.seed;
const next = (n) => { x = Math.imul(x, 1103515245) + 12345 >>> 0; return (x >>> 8) % n; };
const e = new WebAssembly.Instance(new WebAssembly.Module(` + crossing + `), { m: { f() {} } }).exports;
const t = new WebAssembly.Table({ element: 'anyfunc', initial: 4 }), g = new WebAssembly.Global({ value: 'i32', mutable: true }, 1), m = new WebAssembly.Memory({ initial: 1 });
t.set(0, e.g);
const real = Array.prototype[Symbol.iterator];
const values = [0, 1, 2, 3, -1, 0x7f, 0x70, 0x6f, 0x7b, 16383, 16384, 65536, 2 ** 31, 2 ** 32 - 1, 2 ** 53, -(2 ** 53), NaN, undefined, null, {}, 'x', e.m.buffer, new ArrayBuffer(8), 5n];
let on = false, tries = 0;
Array.prototype[Symbol.iterator] = function () {
  if (!on) return Reflect.apply(real, this, []);
  tries++;
  let n = args.short ? next(3) : 6; const op = args.op ?? next(19); let i = 0;
  return { next: () => (i > n ? { done: true } : { done: false, value: i++ === 0 ? op : values[next(values.length)] }) };
};
const seen = {};
for (let i = 0; i < 400; i++) {
  let k = 'gave'; on = true;
  try { [() => t.length, () => m.grow(0), () => t.get(0), () => g.value, () => new WebAssembly.Module(new Uint8Array(8))][next(5)](); } catch (x) { k = x?.name; }
  on = false; seen[k] = (seen[k] ?? 0) + 1;
}
return JSON.stringify([tries, seen]);`)
	for op := -1; op < 19; op++ {
		for _, short := range []bool{false, true} {
			p := testPlugin(js)
			p.memory = 128 << 20
			a := map[string]any{"seed": 77 + op, "short": short}
			if op >= 0 {
				a["op"] = op
			}
			if got := words(running(t, p).tool(t, a)); !strings.HasPrefix(got, "[") && got != "The plugin's code stopped." {
				t.Errorf("%v: %s", a, got)
			}
		}
	}
}

// Modules damaged anywhere: refused, or they run in their place.
func TestDamagedModules(t *testing.T) {
	js := serving(`
const seen = {};
let x = args.seed;
const next = (n) => { x = Math.imul(x, 1103515245) + 12345 >>> 0; return (x >>> 8) % n; };
const base = args.list.map((l) => new Uint8Array(l));
const table = new WebAssembly.Table({ element: 'anyfunc', initial: 4 }), memory = new WebAssembly.Memory({ initial: 1, maximum: 9 }), global = new WebAssembly.Global({ value: 'i32', mutable: true }, 1);
const imports = new Proxy({}, { get: () => new Proxy({}, { get: (_, k) => [() => 1, table, memory, global][next(4)] }) });
for (let i = 0; i < args.n; i++) {
  const b = base[i % base.length].slice();
  for (let k = next(4); k >= 0; k--) b[8 + next(b.length - 8)] = next(3) ? next(16) : next(256);
  let k;
  try { const e = new WebAssembly.Instance(new WebAssembly.Module(b), imports).exports; k = 'ran'; for (const f of Object.values(e)) if (typeof f === 'function' && !args.loops) k = 'exports'; } catch (e) { k = e.name; }
  seen[k] = (seen[k] ?? 0) + 1;
}
new Uint8Array(memory.buffer)[5] = 1; table.get(0);
return JSON.stringify(seen);`)
	var list [][]int
	for _, f := range []string{"testdata/self-check/dist/more.wasm", "testdata/self-check/dist/check.wasm"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		n := make([]int, len(b))
		for i, c := range b {
			n[i] = int(c)
		}
		list = append(list, n)
	}
	p := testPlugin(js)
	p.memory = 256 << 20
	for seed := 1; seed <= 6; seed++ {
		got := words(running(t, p).tool(t, map[string]any{"seed": seed * 7919, "n": 1200, "list": list}))
		var m map[string]int
		if json.Unmarshal([]byte(got), &m) != nil {
			t.Errorf("seed %d: %s", seed, got)
		}
	}
}

// rsaKey is a new RSA key, private.
func rsaKey(t *testing.T) *jwk {
	t.Helper()
	var ring keyring
	v, _, err := ring.do(cryptoRequest{Op: "generate", Extractable: true, Usages: []string{"sign", "verify"}, Alg: algorithm{Name: "RSA-PSS", Hash: "SHA-256", ModulusLength: 1024}, Params: map[string]int{"publicExponent": 0}, Parts: []int{3}}, []byte{1, 0, 1})
	if err != nil {
		t.Fatal(err)
	}
	h := v.(map[string]any)["privateKey"].(map[string]any)["handle"].(int)
	j, _, err := ring.do(cryptoRequest{Op: "export", Key: h, Format: "jwk"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(j)
	var out jwk
	_ = json.Unmarshal(b, &out)
	return &out
}

// A salt longer than its key can carry is refused before room is made for it.
func TestSaltLength(t *testing.T) {
	var ring keyring
	v, _, err := ring.do(cryptoRequest{Op: "import", Format: "jwk", Usages: []string{"sign"}, Alg: algorithm{Name: "RSA-PSS", Hash: "SHA-256"}, JWK: rsaKey(t)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := v.(map[string]any)["handle"].(int)
	for _, salt := range []int{32, 300 << 20, 1 << 62} {
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		func() {
			defer func() {
				if x := recover(); x != nil {
					t.Errorf("salt %d: this ends the plugin's process: panic: %v", salt, x)
				}
			}()
			_, _, err = ring.do(cryptoRequest{Op: "sign", Key: h, Alg: algorithm{Name: "RSA-PSS", SaltLength: salt}, Parts: []int{1}}, []byte("a"))
		}()
		runtime.ReadMemStats(&b)
		if n := (b.TotalAlloc - a.TotalAlloc) >> 20; n > 64 {
			t.Errorf("salt %d: %d MB taken, then: %v", salt, n, err)
		}
	}
}

// RSA keys no honest program makes: refused, or an error, never a panic.
func TestOddKeys(t *testing.T) {
	good := rsaKey(t)
	try := func(what string, j jwk) {
		defer func() {
			if x := recover(); x != nil {
				t.Errorf("%s: panic: %v", what, x)
			}
		}()
		for _, alg := range []string{"RSA-PSS", "RSASSA-PKCS1-v1_5", "RSA-OAEP"} {
			var ring keyring
			k := j
			v, _, err := ring.do(cryptoRequest{Op: "import", Format: "jwk", Extractable: true, Usages: []string{"sign", "verify", "encrypt", "decrypt"}, Alg: algorithm{Name: alg, Hash: "SHA-256"}, JWK: &k}, nil)
			if err != nil {
				continue
			}
			h := v.(map[string]any)["handle"].(int)
			for _, op := range []string{"sign", "encrypt", "decrypt", "verify", "export"} {
				_, _, _ = ring.do(cryptoRequest{Op: op, Format: "pkcs8", Key: h, Alg: algorithm{Name: alg, SaltLength: 32}, Parts: []int{128, 128}}, make([]byte, 256))
				_, _, _ = ring.do(cryptoRequest{Op: op, Format: "jwk", Key: h, Alg: algorithm{Name: alg, SaltLength: 32}, Parts: []int{8, 128}}, make([]byte, 256))
			}
		}
	}
	even := *good
	even.N = "gAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	even.D, even.P, even.Q = "", "", ""
	try("an even modulus", even)
	big := *good
	big.D, big.E = "", "_____w"
	try("a large exponent", big)
	one := *good
	one.P, one.Q = "AQ", good.N
	try("a prime of 1", one)
	swap := *good
	swap.D = "AQ"
	try("d is 1", swap)
	none := *good
	none.P, none.Q = "", ""
	try("no primes", none)
}
