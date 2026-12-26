package plugin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"runtime/metrics"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

// quickjs is QuickJS-NG v0.19.0's own release build for embedding,
// qjs-wasi-reactor.wasm (https://github.com/quickjs-ng/quickjs, MIT; see
// js/LICENSE.quickjs-ng), byte for byte.
//
//go:embed js/quickjs-ng-0.19.0.wasm
var quickjs []byte

const quickjsHash = "39f06eb93b348a223c22b0ad50f98497825ea19ded23bf19e0d0e1eded979bb2"

//go:embed js/prelude.js
var prelude string

// vm is one JavaScript engine: QuickJS compiled to WebAssembly, so the code
// in it can touch only its own memory. It is given a clock, random numbers
// and a pipe to this process, and no files, environment, programs or
// network. Only one goroutine may use it.
type vm struct {
	ctx      context.Context
	rt       wazero.Runtime
	mod      api.Module
	fn       map[string]*pooled
	js, jsrt uint64 // JSContext*, JSRuntime*
	slot     uint32 // 32 bytes for arguments and lengths
	undef    uint64
	dispatch uint64
	take     uint64
	takeBuf  uint64
	pipe     pipe
	wasm     *wasm // the plugin's WebAssembly modules
	nativeAt uint32
	slow     bool
	// wasmCache keeps the compiled form of the plugin's own modules, which
	// ownWasm has by their SHA-256.
	wasmCache string
	ownWasm   map[[32]byte]bool
	limit     time.Time // when the code must have stopped to wait; zero: never
	halted    bool      // it was stopped, for good

	// tidies: this process collects garbage only between steps of the code
	// (tidy), never by itself. See Command.
	tidies  bool
	made    []metrics.Sample
	tidied  uint64
	checked time.Time

	// What this process holds outside the sandbox (stacks and instances of
	// modules, answers not read yet) may be as much again as what is in it.
	most, base int64
}

// errVM is the engine itself failing (out of memory for good, or ended by
// the plugin's code), not an exception the code could catch.
var errVM = errors.New("the plugin's code stopped")

type vmOptions struct {
	Memory   int64  // the most memory it may use, in bytes
	Slow     bool   // interpret, where this system lets no program make code
	CacheDir string // where its compiled form is kept between runs
	WasmDir  string // where that of the plugin's own WebAssembly modules is
	OwnWasm  map[[32]byte]bool
	Alone    bool // the process ends with it
}

// newVM starts a sandbox. Where the system lets no program make code (some
// hardened ones), it interprets instead: slower, the same otherwise.
func newVM(ctx context.Context, o vmOptions) (v *vm, err error) {
	defer func() {
		if x := recover(); x != nil {
			v, err = nil, fmt.Errorf("this system can't run plugins: %v", x)
			if !o.Slow {
				o.Slow, o.CacheDir, o.WasmDir = true, "", ""
				v, err = newVM(ctx, o)
			}
		}
	}()
	return startVM(ctx, o)
}

func startVM(ctx context.Context, o vmOptions) (*vm, error) {
	if h := sha256.Sum256(quickjs); hex.EncodeToString(h[:]) != quickjsHash {
		return nil, errors.New("this engine's copy of QuickJS is damaged")
	}
	cfg := wazero.NewRuntimeConfig()
	if o.Slow {
		cfg = wazero.NewRuntimeConfigInterpreter()
	}
	// All its memory has its place from the start (the system gives it only
	// as it is used): growing never copies it.
	cfg = cfg.WithMemoryLimitPages(uint32(o.Memory >> 16)).WithMemoryCapacityFromMax(true)
	if o.CacheDir != "" {
		if c, err := wazero.NewCompilationCacheWithDir(o.CacheDir); err == nil {
			cfg = cfg.WithCompilationCache(c)
		}
	}
	v := &vm{ctx: ctx, rt: wazero.NewRuntimeWithConfig(ctx, cfg), fn: map[string]*pooled{}, slow: o.Slow, wasmCache: o.WasmDir, ownWasm: o.OwnWasm, made: []metrics.Sample{{Name: "/gc/heap/allocs:bytes"}, {Name: "/memory/classes/heap/objects:bytes"}}}
	v.pipe.used = v.tidy
	fail := func(err error) (*vm, error) {
		_ = v.rt.Close(ctx)
		return nil, err
	}
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, v.rt); err != nil {
		return fail(err)
	}
	code, err := v.rt.CompileModule(ctx, quickjs)
	if err != nil {
		return fail(err)
	}
	// No WithFS, WithEnv or WithSysNanosleep: every path is refused, the
	// environment is empty, and nothing in it can wait.
	with := ctx
	if o.Alone {
		with = withSpace(ctx, o.Memory)
	}
	v.mod, err = v.rt.InstantiateModule(with, code, wazero.NewModuleConfig().WithName("plugin").
		WithStdin(&v.pipe).WithStdout(&v.pipe).WithRandSource(rand.Reader).
		WithSysWalltime().WithSysNanotime().WithStartFunctions("_initialize"))
	if err != nil {
		return fail(err)
	}
	for _, n := range []string{"malloc", "free", "JS_NewRuntime", "JS_SetMemoryLimit", "JS_NewContext", "js_std_init_handlers", "js_init_module_std", "JS_Eval", "JS_Call", "JS_FreeValue",
		"JS_HasException", "JS_GetException", "JS_ToCStringLen2", "JS_FreeCString", "JS_ParseJSON", "JS_NewArrayBufferCopy", "JS_GetArrayBuffer", "JS_ExecutePendingJob", "JS_SetInterruptHandler", "JS_NewArrayBuffer", "JS_DetachArrayBuffer", "JS_DupValue", "JS_NewCFunction2"} {
		if v.mod.ExportedFunction(n) == nil {
			return fail(fmt.Errorf("QuickJS has no %s", n))
		}
		v.fn[n] = &pooled{mod: v.mod, name: n, size: 8}
	}
	if err := v.init(o); err != nil {
		return fail(err)
	}
	if err := v.watch(); err != nil {
		return fail(err)
	}
	if v.wasm, err = newWasm(v); err != nil {
		return fail(err)
	}
	return v, nil
}

// watch gives QuickJS two of this process's functions: tick, which it asks
// every few thousand steps whether to go on, and native, for WebAssembly.
// (The sandbox's own way to stop code, WithCloseOnContextDone, makes all of
// it about five times slower.)
func (v *vm) watch() error {
	_, err := v.rt.NewHostModuleBuilder("batiyao").NewFunctionBuilder().WithFunc(func(_, _ uint32) uint32 {
		if v.tick() {
			return 1
		}
		return 0
	}).Export("tick").NewFunctionBuilder().WithFunc(func(_ uint32, _ uint64, count, at uint32) uint64 {
		a := make([]uint64, min(count, 5))
		for i := range a {
			a[i], _ = v.mod.Memory().ReadUint64Le(at + 8*uint32(i))
		}
		return v.wasm.native(a)
	}).Export("native").Instantiate(v.ctx)
	if err != nil {
		return err
	}
	const i32, i64 = "\x7f", "\x7e"
	var at [2]uint64
	for i, code := range [][]byte{hookModule("tick", i32+i32, i32), hookModule("native", i32+i64+i32+i32, i64)} {
		m, err := v.rt.InstantiateWithConfig(v.ctx, code, wazero.NewModuleConfig().WithName(""))
		if err != nil {
			return err
		}
		r, err := m.ExportedFunction("add").Call(v.ctx)
		if err != nil {
			return err
		}
		at[i] = r[0]
	}
	v.nativeAt = uint32(at[1])
	_, err = v.call("JS_SetInterruptHandler", v.jsrt, at[0], 0)
	return err
}

// tick says whether the code has to stop now.
func (v *vm) tick() bool {
	now := time.Now()
	if now.Sub(v.checked) > 20*time.Millisecond {
		v.checked = now
		v.tidy()
	}
	if v.ctx.Err() != nil || !v.limit.IsZero() && now.After(v.limit) {
		v.halted = true
	}
	return v.halted
}

// tidy collects garbage once enough of it may be there. Only the goroutine
// that runs the code may call it: then the code is standing still.
func (v *vm) tidy() {
	if !v.tidies {
		return
	}
	if made, _ := v.heap(); made-v.tidied > 64<<20 {
		v.collect()
	}
}

// heap is how much this process has made in all, and what it holds now.
func (v *vm) heap() (made uint64, holds int64) {
	metrics.Read(v.made)
	return v.made[0].Value.Uint64(), int64(v.made[1].Value.Uint64())
}

func (v *vm) collect() {
	runtime.GC()
	v.tidied, _ = v.heap()
}

// weigh takes what this process holds now for none of the plugin's.
func (v *vm) weigh(most int64) {
	if !v.tidies {
		v.collect()
	}
	v.most = most
	_, v.base = v.heap()
}

// spare says whether the plugin may have more made for it outside the
// sandbox. Like tidy, it is for the goroutine that runs the code. With sure
// it always looks for garbage before it says no.
func (v *vm) spare(sure bool) bool {
	made, holds := v.heap()
	if v.most == 0 || holds-v.base <= v.most {
		return true
	}
	if !sure && made-v.tidied < 16<<20 {
		return false // it was no a moment ago
	}
	v.collect()
	_, holds = v.heap()
	return holds-v.base <= v.most
}

func (v *vm) init(o vmOptions) error {
	p, err := v.call("malloc", 32)
	if err != nil || p == 0 {
		return errVM
	}
	v.slot = uint32(p)
	// A bare engine: the language only. QuickJS's own std module (files, code
	// from text) is loaded for the prelude's pipe alone, under a name no
	// plugin can know, and the os and bytecode modules not at all, so
	// import() finds nothing.
	if v.jsrt, err = v.call("JS_NewRuntime"); err != nil || v.jsrt == 0 {
		return errVM
	}
	if _, err = v.call("JS_SetMemoryLimit", v.jsrt, uint64(o.Memory-(16<<20))); err != nil {
		return err
	}
	if _, err = v.call("js_std_init_handlers", v.jsrt); err != nil {
		return err
	}
	if v.js, err = v.call("JS_NewContext", v.jsrt); err != nil || v.js == 0 {
		return errVM
	}
	secret := "batiyao-" + rand.Text()
	name, err := v.put([]byte(secret))
	if err != nil {
		return err
	}
	if m, err := v.call("js_init_module_std", v.js, name); err != nil || m == 0 {
		return errVM
	}
	_, _ = v.call("free", name)
	if v.undef, err = v.eval("undefined", "start"); err != nil {
		return err
	}
	if _, err := v.evalAs("import * as std from '"+secret+"'; globalThis.__std = std;", "start", 1); err != nil {
		return err
	}
	if _, err := v.call("JS_ExecutePendingJob", v.jsrt, uint64(v.slot)); err != nil {
		return err
	}
	// The prelude closes the rest off and leaves the three functions the
	// messages go through.
	if _, err := v.eval(prelude, "batiyao"); err != nil {
		return fmt.Errorf("the prelude: %w", err)
	}
	for _, f := range []struct {
		at *uint64
		i  string
	}{{&v.dispatch, "0"}, {&v.take, "1"}, {&v.takeBuf, "2"}} {
		if *f.at, err = v.eval("__batiyao["+f.i+"]", "start"); err != nil {
			return err
		}
	}
	_, err = v.eval("delete globalThis.__batiyao", "start")
	return err
}

func (v *vm) close() {
	if v.wasm != nil {
		v.wasm.close()
	}
	_ = v.rt.Close(v.ctx)
}

func (v *vm) call(name string, a ...uint64) (uint64, error) {
	r, err := v.fn[name].call(v.ctx, a...)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", errVM, err)
	}
	if v.halted {
		return 0, errVM
	}
	return r, nil
}

// put copies b, with a zero after it, into the engine's memory.
func (v *vm) put(b []byte) (uint64, error) {
	p, err := v.call("malloc", uint64(len(b)+1))
	if err != nil {
		return 0, err
	}
	if p == 0 {
		return 0, errNoMemory
	}
	if !v.mod.Memory().Write(uint32(p), b) || !v.mod.Memory().WriteByte(uint32(p)+uint32(len(b)), 0) {
		return 0, errVM
	}
	return p, nil
}

var errNoMemory = errors.New("the plugin ran out of memory")

// thrown is the exception the last call left, or nil.
func (v *vm) thrown() error {
	if has, err := v.call("JS_HasException", v.js); err != nil || has == 0 {
		return err
	}
	x, err := v.call("JS_GetException", v.js)
	if err != nil {
		return err
	}
	s, err := v.text(x)
	if err != nil {
		return err
	}
	if s == "InternalError: out of memory" {
		return errNoMemory
	}
	return errors.New(s)
}

// eval runs a classic script and gives its last value.
func (v *vm) eval(src, name string) (uint64, error) { return v.evalAs(src, name, 0) }

// evalAs runs a script (0) or a module (1).
func (v *vm) evalAs(src, name string, kind uint64) (uint64, error) {
	p, err := v.put([]byte(src))
	if err != nil {
		return 0, err
	}
	n, err := v.put([]byte(name))
	if err != nil {
		return 0, err
	}
	x, err := v.call("JS_Eval", v.js, p, uint64(len(src)), n, kind)
	if err != nil {
		return 0, err
	}
	_, _ = v.call("free", p)
	_, _ = v.call("free", n)
	return x, v.thrown()
}

// text is a JavaScript value as a string; it frees the value.
func (v *vm) text(x uint64) (string, error) {
	p, err := v.call("JS_ToCStringLen2", v.js, uint64(v.slot), x, 0)
	if err != nil {
		return "", err
	}
	if p == 0 {
		_, _ = v.call("JS_FreeValue", v.js, x)
		return "", errNoMemory
	}
	n, _ := v.mod.Memory().ReadUint32Le(v.slot)
	b, ok := v.mod.Memory().Read(uint32(p), n)
	if !ok {
		return "", errVM
	}
	s := string(b)
	if _, err := v.call("JS_FreeCString", v.js, p); err != nil {
		return "", err
	}
	_, err = v.call("JS_FreeValue", v.js, x)
	return s, err
}

// invoke calls one of the prelude's functions.
func (v *vm) invoke(f uint64, args ...uint64) (uint64, error) {
	for i, a := range args {
		v.mod.Memory().WriteUint64Le(v.slot+8+uint32(8*i), a)
	}
	x, err := v.call("JS_Call", v.js, f, v.undef, uint64(len(args)), uint64(v.slot+8))
	if err != nil {
		return 0, err
	}
	for _, a := range args {
		if _, err := v.call("JS_FreeValue", v.js, a); err != nil {
			return 0, err
		}
	}
	return x, v.thrown()
}

// parsed is a JavaScript value from JSON.
func (v *vm) parsed(b []byte) (uint64, error) {
	p, err := v.put(b)
	if err != nil {
		return 0, err
	}
	n, err := v.put([]byte("message"))
	if err != nil {
		return 0, err
	}
	x, err := v.call("JS_ParseJSON", v.js, p, uint64(len(b)), n)
	if err != nil {
		return 0, err
	}
	_, _ = v.call("free", p)
	_, _ = v.call("free", n)
	return x, v.thrown()
}

// message is one message to or from the code in the engine: JSON and, for
// what would be wasteful as JSON, bytes beside it.
type message struct {
	json []byte
	buf  []byte
	run  func() // or something of the engine's own to do between messages
}

// send gives the code a message, lets it run until it waits, and returns
// what it sent meanwhile.
func (v *vm) send(m message) ([]message, error) {
	x, err := v.parsed(m.json)
	if err != nil {
		return nil, err
	}
	b := v.undef
	if m.buf != nil {
		p, err := v.put(m.buf)
		if err != nil {
			return nil, err
		}
		if b, err = v.call("JS_NewArrayBufferCopy", v.js, p, uint64(len(m.buf))); err != nil {
			return nil, err
		}
		_, _ = v.call("free", p)
		if err := v.thrown(); err != nil {
			return nil, err
		}
	}
	r, err := v.invoke(v.dispatch, x, b)
	if err != nil {
		return nil, err
	}
	_, _ = v.call("JS_FreeValue", v.js, r)
	return v.run()
}

// run lets the code go on until it waits, and returns what it sent.
func (v *vm) run() ([]message, error) {
	for {
		n, err := v.call("JS_ExecutePendingJob", v.jsrt, uint64(v.slot))
		if err != nil {
			return nil, err
		}
		if int32(n) < 0 {
			if err := v.thrown(); errors.Is(err, errVM) || errors.Is(err, errNoMemory) {
				return nil, err
			}
			continue
		}
		if n == 0 {
			break
		}
	}
	var out []message
	total := 0
	for {
		x, err := v.invoke(v.take)
		if err != nil {
			return nil, err
		}
		s, err := v.text(x)
		if err != nil {
			return nil, err
		}
		if s == "" {
			return out, nil
		}
		// One buffer can be sent any number of times, so what it takes here
		// has a limit of its own.
		if total += len(s); total > maxSent {
			return nil, errNoMemory
		}
		m := message{json: []byte(s)}
		b, err := v.invoke(v.takeBuf)
		if err != nil {
			return nil, err
		}
		if b != v.undef {
			p, err := v.call("JS_GetArrayBuffer", v.js, uint64(v.slot), b)
			if err != nil {
				return nil, err
			}
			n, _ := v.mod.Memory().ReadUint32Le(v.slot)
			if total += int(n); total > maxSent {
				return nil, errNoMemory
			}
			raw, ok := v.mod.Memory().Read(uint32(p), n)
			if !ok {
				return nil, errVM
			}
			m.buf = append([]byte{}, raw...)
			_, _ = v.call("JS_FreeValue", v.js, b)
		}
		out = append(out, m)
	}
}

// pipe answers the few things the code can't wait for: random bytes, and
// text to and from UTF-8, which is slow in JavaScript. The prelude writes a
// request (a letter, then its data) and reads the answer: its length, then
// its bytes.
type pipe struct {
	in, out []byte
	used    func()
	n       int
}

func (p *pipe) Write(b []byte) (int, error) {
	if len(p.in)+len(b) > maxMemory {
		return 0, errNoMemory
	}
	p.in = append(p.in, b...)
	if p.n += len(b); p.n > 16<<20 {
		p.n = 0
		p.used()
	}
	return len(b), nil
}

func (p *pipe) Read(b []byte) (int, error) {
	if len(p.in) > 0 {
		op, data := p.in[0], p.in[1:]
		var r []byte
		n := uint32(0)
		switch op {
		case 'r':
			k, _ := strconv.Atoi(string(data))
			r = make([]byte, min(max(k, 0), 65536))
			_, _ = rand.Read(r)
			n = uint32(len(r))
		case 'e':
			r = validUTF8(joinSurrogates(data))
			n = uint32(len(r))
		case 'd':
			r = validUTF8(data)
			n = uint32(len(r))
		case 'u': // new URL(ref, base)
			var q []string
			if json.Unmarshal(validUTF8(data), &q) == nil && len(q) > 0 {
				var base *string
				if len(q) > 1 {
					base = &q[1]
				}
				if u := readURL(q[0], base); u != nil {
					r, _ = json.Marshal(u)
				}
			}
			n = uint32(len(r))
		case 'D': // fatal: true
			if r, n = data, uint32(len(data)); !utf8.Valid(data) {
				r, n = nil, 0xffffffff
			}
		}
		p.out = append(binary.LittleEndian.AppendUint32(nil, n), r...)
		p.in = nil
	}
	if len(p.out) == 0 {
		// Never an end of file: it would stay for good.
		b[0] = 0
		return 1, nil
	}
	n := copy(b, p.out)
	p.out = p.out[n:]
	return n, nil
}

// validUTF8 is b with every malformed part as U+FFFD, the way browsers
// decode: one for the longest start of a character that breaks off.
func validUTF8(b []byte) []byte {
	if utf8.Valid(b) {
		return b
	}
	out := make([]byte, 0, len(b)+16)
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError && n == 1 {
			n = brokenLen(b)
			out = append(out, 0xef, 0xbf, 0xbd)
		} else {
			out = append(out, b[:n]...)
		}
		b = b[n:]
	}
	return out
}

// joinSurrogates makes one U+FFFD of each half of a character pair that
// stands alone in a JavaScript string, which QuickJS writes as three bytes.
func joinSurrogates(b []byte) []byte {
	if utf8.Valid(b) {
		return b
	}
	out := append([]byte{}, b...)
	for i := 0; i+2 < len(out); i++ {
		if out[i] == 0xed && out[i+1] >= 0xa0 && out[i+1] <= 0xbf && out[i+2]&0xc0 == 0x80 {
			copy(out[i:], "\uFFFD")
			i += 2
		}
	}
	return out
}

func brokenLen(b []byte) int {
	need, lo, hi := 0, byte(0x80), byte(0xbf)
	switch c := b[0]; {
	case c >= 0xc2 && c <= 0xdf:
		need = 1
	case c >= 0xe0 && c <= 0xef:
		need = 2
		if c == 0xe0 {
			lo = 0xa0
		} else if c == 0xed {
			hi = 0x9f
		}
	case c >= 0xf0 && c <= 0xf4:
		need = 3
		if c == 0xf0 {
			lo = 0x90
		} else if c == 0xf4 {
			hi = 0x8f
		}
	}
	n := 1
	for n <= need && n < len(b) && b[n] >= lo && b[n] <= hi {
		lo, hi = 0x80, 0xbf
		n++
	}
	return n
}
