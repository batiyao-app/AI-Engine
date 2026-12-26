package plugin

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/experimental/table"
)

// WebAssembly inside the sandbox. QuickJS has none, so a plugin's modules
// run beside it, in the same wazero: js/webassembly.js is the WebAssembly
// object a plugin sees, and asks this file for everything through one
// function, native.
//
// A module's memory is a piece of QuickJS's own, so both see each other's
// writes at once, and a module can touch nothing but its piece. What passes
// between the two are numbers in a row of 8-byte slots, also in QuickJS's
// memory. Functions, tables and the rest go by number: a function reference
// is a pointer inside wazero, and never leaves this file.

//go:embed js/webassembly.js
var webAssembly string

const (
	slotCount   = 1 << 14
	maxNested   = 1000      // calls from JavaScript to a module and back, one inside the other
	maxModuleMB = 64        // of modules in one run of a plugin
	maxTables   = 256 << 20 // bytes of tables in one run
)

// errThrown is JavaScript's own exception on its way out through a module.
// QuickJS keeps it meanwhile.
var errThrown = errors.New("thrown in JavaScript")

// A JavaScript value as QuickJS keeps it in wasm32: a tag above 32 bits, or
// a number with its bits moved by addend.
const (
	jsException = 6 << 32
	jsAddend    = 0x7ff8000a << 32
)

// number is a JavaScript number as a whole one.
func number(x uint64) int64 {
	if x>>32 == 0 {
		return int64(int32(x))
	}
	f := math.Float64frombits(x + jsAddend)
	if f != math.Trunc(f) || math.Abs(f) > 1<<53 {
		return -1
	}
	return int64(f)
}

// wasm is the WebAssembly side of one vm.
type wasm struct {
	v     *vm
	rt    wazero.Runtime // made for the first module
	slots uint32         // where the slots are
	enter uint64         // JavaScript's function that runs an imported one
	why   error          // of the last call that failed

	mods    []*wasmModule
	byHash  map[[32]byte]*wasmModule
	funcs   []*wasmFunc
	mems    []*piece
	tables  []*wasmTable
	globals []*wasmGlobal

	sigs    []sig // every type a function here may have, the last found first
	defs    map[api.FunctionDefinition]int
	raw     map[uint64]int // a function reference: the function
	scratch *wasmTable     // to find out what a reference is
	nested  int
	bytes   int
	entries int64
}

type wasmModule struct {
	*binaryModule
	code []byte                // renamed
	made wazero.CompiledModule // for the next instance
	own  bool                  // one of the plugin's files
}

// wasmFunc is a function JavaScript can hold: a module's, or (js) one of
// JavaScript's that a module was given and hands out.
type wasmFunc struct {
	sig  sig
	name string // its number in its module: what JavaScript calls it
	fn   *pooled
	js   int
	from *wasmTable // with a reference to it, at
	at   uint32
}

type wasmTable struct {
	mod  api.Module // the module that has it, as name
	name string
	typ  byte
	l    limitsOf
	help api.Module // exports it as x
	fns  map[string]*pooled
}

type wasmGlobal struct {
	mod  api.Module
	name string
	typ  byte
	mut  bool
	g    api.Global
	as   api.Module // exports it as x
}

// piece is a part of QuickJS's memory that is a module's.
type piece struct {
	w      *wasm
	at     uint32
	size   uint32
	room   uint32
	buffer uint64 // the ArrayBuffer JavaScript has of it, or 0
	mod    api.Module
	mem    api.Memory
	l      limitsOf
}

func (p *piece) Reallocate(n uint64) []byte {
	v := p.w.v
	if n > maxMemory {
		return nil
	}
	size := uint32(n)
	mem := v.mod.Memory()
	if size > p.room {
		// Some more than it asks: many grow by a little at a time. The first
		// size is most often the last.
		room := size
		if p.size > 0 {
			room += min(size/2, 32<<20)
		}
		at, err := v.call("malloc", uint64(room))
		if err == nil && at == 0 {
			room = size
			at, err = v.call("malloc", uint64(room))
		}
		if err != nil || at == 0 {
			return nil
		}
		to, ok := mem.Read(uint32(at), room)
		if !ok {
			return nil
		}
		if old, ok := mem.Read(p.at, p.size); ok {
			copy(to, old)
		}
		p.drop()
		if p.room > 0 {
			_, _ = v.call("free", uint64(p.at))
		}
		p.at, p.room = uint32(at), room
	} else {
		p.drop()
	}
	if p.room == 0 {
		return []byte{}
	}
	b, ok := mem.Read(p.at, p.room)
	if !ok {
		return nil
	}
	if size > p.size {
		clear(b[p.size:size])
	}
	p.size = size
	return b[:size:size]
}

func (p *piece) Free() {}

// drop takes the memory away from the ArrayBuffer JavaScript has of it, as
// growing does in a browser.
func (p *piece) drop() {
	if p.buffer != 0 {
		_, _ = p.w.v.call("JS_DetachArrayBuffer", p.w.v.js, p.buffer)
		_, _ = p.w.v.call("JS_FreeValue", p.w.v.js, p.buffer)
		p.buffer = 0
	}
}

// pooled is an exported function. One handle can't be entered again while
// it runs, so each call takes one that is free.
type pooled struct {
	mod  api.Module
	name string
	size int
	idle []*handle
}

type handle struct {
	fn    api.Function
	stack []uint64
}

func (p *pooled) take() *handle {
	if n := len(p.idle); n > 0 {
		h := p.idle[n-1]
		p.idle = p.idle[:n-1]
		return h
	}
	return &handle{p.mod.ExportedFunction(p.name), make([]uint64, p.size)}
}

func (p *pooled) call(ctx context.Context, a ...uint64) (uint64, error) {
	h := p.take()
	copy(h.stack, a)
	err := h.fn.CallWithStack(ctx, h.stack)
	r := h.stack[0]
	p.idle = append(p.idle, h)
	return r, err
}

func newWasm(v *vm) (*wasm, error) {
	w := &wasm{v: v, defs: map[api.FunctionDefinition]int{}, raw: map[uint64]int{}, byHash: map[[32]byte]*wasmModule{}}
	at, err := v.call("malloc", 8*slotCount)
	if err != nil || at == 0 {
		return nil, errVM
	}
	w.slots = uint32(at)
	name, err := v.put([]byte("native"))
	if err != nil {
		return nil, err
	}
	fn, err := v.call("JS_NewCFunction2", v.js, uint64(v.nativeAt), name, 5, 0, 0)
	if err != nil {
		return nil, err
	}
	_, _ = v.call("free", name)
	buffer, err := v.call("JS_NewArrayBuffer", v.js, at, 8*slotCount, 0, 0, 0, 0)
	if err != nil {
		return nil, err
	}
	begin, err := v.eval(webAssembly, "WebAssembly")
	if err != nil {
		return nil, err
	}
	if w.enter, err = v.invoke(begin, fn, buffer); err != nil {
		return nil, fmt.Errorf("WebAssembly: %w", err)
	}
	return w, nil
}

func (w *wasm) runtime() wazero.Runtime {
	if w.rt == nil {
		cfg := wazero.NewRuntimeConfig()
		if w.v.slow {
			cfg = wazero.NewRuntimeConfigInterpreter()
		}
		if w.v.wasmCache != "" && isDir(filepath.Dir(w.v.wasmCache)) { // not when it was removed meanwhile
			if c, err := wazero.NewCompilationCacheWithDir(w.v.wasmCache); err == nil {
				cfg = cfg.WithCompilationCache(c)
			}
		}
		w.rt = wazero.NewRuntimeWithConfig(w.v.ctx, cfg.WithDebugInfoEnabled(false))
	}
	return w.rt
}

func (w *wasm) close() {
	if w.rt != nil {
		_ = w.rt.Close(w.v.ctx)
	}
}

// problem is an error the plugin's code gets, of this type.
type problem struct{ typ, text string }

func (p *problem) Error() string { return p.text }

func bad(typ, f string, a ...any) error { return &problem{typ, fmt.Sprintf(f, a...)} }

// The things native does. js/webassembly.js has the same list.
const (
	opCompile = iota
	opCustom
	opInstantiate
	opCall
	opWhy
	opSig
	opMemory
	opBuffer
	opMemoryGrow
	opTable
	opTableGet
	opTableSet
	opTableGrow
	opTableSize
	opGlobal
	opGlobalGet
	opGlobalSet
	opLive
)

// native is what JavaScript calls. A whole number comes back, or a value;
// -1 for something that failed (opWhy says why).
func (w *wasm) native(a []uint64) uint64 {
	if len(a) == 0 || w == nil {
		return w.fail(errVM)
	}
	n := make([]int64, 5)
	for i := range a[:min(len(a), 5)] {
		n[i] = number(a[i])
	}
	var r uint64
	var i int64
	var err error
	switch n[0] {
	case opCompile:
		r, err = w.compile(a[1], n[2], n[3])
	case opCustom:
		if m := pick(w.mods, n[1]); m != nil && n[2] >= 0 && n[2] < int64(len(m.customs)) {
			r, err = w.copied(m.customs[n[2]].data)
		} else {
			err = errVM
		}
	case opInstantiate:
		r, err = w.instantiate(n[1], n[2])
	case opCall:
		err = w.call(n[1], n[2])
	case opWhy:
		var p *problem
		if !errors.As(w.why, &p) {
			p = &problem{"RuntimeError", "it failed"}
		}
		r, err = w.value([]string{p.typ, p.text})
	case opSig:
		f := pick(w.funcs, n[1])
		if f == nil {
			err = errVM
			break
		}
		r, err = w.value([]any{codes(f.sig.params), codes(f.sig.results), f.name})
	case opMemory:
		i, err = w.newMemory(limitsOf{uint32(n[1]), uint32(max(n[2], 0)), n[2] >= 0})
	case opBuffer:
		r, err = w.buffer(n[1])
	case opMemoryGrow:
		i, err = w.growMemory(n[1], n[2])
	case opTable:
		i, err = w.newTable(byte(n[1]), limitsOf{uint32(n[2]), uint32(max(n[3], 0)), n[3] >= 0}, n[4])
	case opTableGet, opTableSet, opTableGrow, opTableSize:
		i, err = w.table(n[0], n[1], n[2], n[3])
	case opGlobal:
		i, err = w.newGlobal(byte(n[1]), n[2] == 1, n[3])
	case opGlobalGet, opGlobalSet:
		err = w.global(n[0], n[1], n[2])
	case opLive:
		r, err = w.live()
	default:
		err = errVM
	}
	if err != nil {
		return w.fail(err)
	}
	if r != 0 {
		return r
	}
	return uint64(uint32(i))
}

const jsMinusOne = 0xffffffff // the number -1

func (w *wasm) fail(err error) uint64 {
	switch {
	case errors.Is(err, errThrown):
		return jsException
	case errors.Is(err, errVM):
		panic(errVM) // out through QuickJS, which has failed too, or has to stop
	}
	w.why = err
	return jsMinusOne
}

func pick[T any](l []*T, i int64) *T {
	if i < 0 || i >= int64(len(l)) {
		return nil
	}
	return l[i]
}

func codes(types string) []int {
	out := make([]int, len(types))
	for i := range types {
		out[i] = int(types[i])
	}
	return out
}

// value makes a JavaScript value of v.
func (w *wasm) value(v any) (uint64, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return 0, err
	}
	return w.v.parsed(b)
}

func (w *wasm) copied(b []byte) (uint64, error) {
	p, err := w.v.put(b)
	if err != nil {
		return 0, err
	}
	x, err := w.v.call("JS_NewArrayBufferCopy", w.v.js, p, uint64(len(b)))
	if err != nil {
		return 0, err
	}
	_, _ = w.v.call("free", p)
	if x == jsException {
		return 0, errThrown
	}
	return x, nil
}

// slot is where slot i is.
func (w *wasm) slot(i int64) uint32 {
	if i < 0 || i >= slotCount {
		panic(errVM)
	}
	return w.slots + 8*uint32(i)
}

func (w *wasm) read(i int64) uint64 {
	x, _ := w.v.mod.Memory().ReadUint64Le(w.slot(i))
	return x
}

func (w *wasm) write(i int64, x uint64) { w.v.mod.Memory().WriteUint64Le(w.slot(i), x) }

// load reads a value of a type from a slot; store writes one.
func (w *wasm) load(typ byte, i int64) (uint64, error) {
	x := w.read(i)
	switch typ {
	case tI32, tF32, tExtern:
		return uint64(uint32(x)), nil
	case tFunc: // 0, or its number and one
		if uint32(x) == 0 {
			return 0, nil
		}
		f := pick(w.funcs, int64(uint32(x))-1)
		if f == nil {
			return 0, errVM
		}
		return w.reference(f, int(uint32(x))-1)
	case tV128:
		return 0, bad("TypeError", "a v128 can't pass between JavaScript and WebAssembly")
	}
	return x, nil
}

func (w *wasm) store(typ byte, i int64, x uint64) error {
	switch typ {
	case tFunc:
		if x == 0 {
			w.write(i, 0)
			return nil
		}
		f, err := w.function(x)
		if err != nil {
			return err
		}
		w.write(i, uint64(f)+1)
		return nil
	case tV128:
		return bad("TypeError", "a v128 can't pass between JavaScript and WebAssembly")
	}
	w.write(i, x)
	return nil
}

// reference is a function's reference, for a table or a module.
func (w *wasm) reference(f *wasmFunc, id int) (uint64, error) {
	x, err := w.tableCall(f.from, "get", uint64(f.at))
	if err != nil {
		return 0, err
	}
	w.raw[x] = id
	return x, nil
}

// function is which function a reference is to. wazero tells only whether
// one in a table has a type, so this tries those there are.
func (w *wasm) function(x uint64) (int, error) {
	if id, ok := w.raw[x]; ok {
		return id, nil
	}
	if w.scratch == nil {
		id, err := w.newTable(tFunc, limitsOf{1, 1, true}, -1)
		if err != nil {
			return 0, err
		}
		w.scratch = w.tables[id]
	}
	if _, err := w.tableCall(w.scratch, "set", 0, x); err != nil {
		return 0, err
	}
	for i, s := range w.sigs {
		f := func() (f api.Function) {
			defer func() { _ = recover() }() // another type
			return table.LookupFunction(w.scratch.help, 0, 0, []byte(s.params), []byte(s.results))
		}()
		if f == nil {
			continue
		}
		copy(w.sigs[1:i+1], w.sigs[:i])
		w.sigs[0] = s
		if id, ok := w.defs[f.Definition()]; ok {
			w.raw[x] = id
			return id, nil
		}
		break
	}
	return 0, bad("TypeError", "a function that can't be handed out")
}

// size is how many 8-byte places a call of it needs.
func (s sig) size() int {
	v := string([]byte{tV128})
	return max(len(s.params)+strings.Count(s.params, v), len(s.results)+strings.Count(s.results, v), 1)
}

func (w *wasm) addSig(s sig) {
	if !slices.Contains(w.sigs, s) {
		w.sigs = append(w.sigs, s)
	}
}

// --- Modules ---

// build has wazero check and compile a module. Its compiled form is kept on
// disk only when it is the plugin's own or the engine's: another may hold
// what somebody asked.
func (w *wasm) build(code []byte, keep bool) (m wazero.CompiledModule, err error) {
	rt := w.runtime()
	defer func() {
		if x := recover(); x != nil {
			m, err = nil, fmt.Errorf("%v", x)
		}
	}()
	if w.v.tidies && len(code) > 1<<20 {
		// Compiling a large one leaves gigabytes behind. The code stands
		// still meanwhile, so garbage can be collected as it comes.
		debug.SetGCPercent(100)
		defer func() { runtime.GC(); debug.SetGCPercent(-1) }()
	}
	if !keep {
		defer w.forget(w.kept())
	}
	return rt.CompileModule(experimental.WithCompilationWorkers(w.v.ctx, min(runtime.NumCPU(), 8)), code)
}

func (w *wasm) kept() map[string]bool {
	if w.v.wasmCache == "" {
		return nil
	}
	out := map[string]bool{}
	_ = filepath.WalkDir(w.v.wasmCache, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out[p] = true
		}
		return nil
	})
	return out
}

func (w *wasm) forget(before map[string]bool) {
	for p := range w.kept() {
		if !before[p] {
			_ = os.Remove(p)
		}
	}
}

func short(err error) string {
	s, _, _ := strings.Cut(err.Error(), "\n")
	return clip(strings.TrimPrefix(s, "wasm error: "), 300)
}

func (w *wasm) compile(buffer uint64, off, n int64) (uint64, error) {
	p, err := w.v.call("JS_GetArrayBuffer", w.v.js, uint64(w.v.slot), buffer)
	if err != nil {
		return 0, err
	}
	size, _ := w.v.mod.Memory().ReadUint32Le(w.v.slot)
	if p == 0 {
		if err := w.v.thrown(); errors.Is(err, errVM) {
			return 0, err
		}
		size = 0
	}
	if off < 0 || n < 0 || off+n > int64(size) {
		return 0, bad("CompileError", "it can't be read")
	}
	b, ok := w.v.mod.Memory().Read(uint32(p)+uint32(off), uint32(n))
	if !ok {
		return 0, bad("CompileError", "it can't be read")
	}
	hash := sha256.Sum256(b)
	m := w.byHash[hash]
	if m == nil {
		if w.bytes += len(b); w.bytes > maxModuleMB<<20 {
			return 0, bad("RangeError", "over %d MB of WebAssembly", maxModuleMB)
		}
		// Its own copy: b is QuickJS's memory.
		bin, err := readModule(slices.Clone(b))
		if err != nil {
			return 0, bad("CompileError", "WebAssembly: %v", err)
		}
		m = &wasmModule{binaryModule: bin, code: bin.renamed(), own: w.v.ownWasm[hash]}
		if m.made, err = w.build(m.code, m.own); err != nil {
			return 0, bad("CompileError", "WebAssembly: %s", short(err))
		}
		w.byHash[hash] = m
		for _, s := range m.types {
			w.addSig(s)
		}
	}
	w.mods = append(w.mods, m)
	kinds := []string{"function", "table", "memory", "global"}
	type desc = []any
	imports, exports, customs := []desc{}, []desc{}, []string{}
	for _, i := range m.imports {
		d := desc{i.module, i.name, kinds[i.kind], int(i.typ), oneIf(i.mutable)}
		if i.kind == kFunc {
			d = append(d, codes(i.sig.params), codes(i.sig.results))
		}
		imports = append(imports, d)
	}
	for _, e := range m.exports {
		exports = append(exports, desc{e.name, kinds[e.kind]})
	}
	for _, c := range m.customs {
		customs = append(customs, c.name)
	}
	return w.value(map[string]any{"id": len(w.mods) - 1, "imports": imports, "exports": exports, "customs": customs})
}

// fits says whether something of size now and a most of l may stand in for
// an import that wants want.
func (want limitsOf) fits(now uint32, l limitsOf) bool {
	return now >= want.min && (!want.hasMax || l.hasMax && l.max <= want.max)
}

// instantiate makes an instance. The slots from base say what each import
// is: its number, and for a function whether it is a module's (1) or
// JavaScript's (0), in the upper half.
func (w *wasm) instantiate(id, base int64) (uint64, error) {
	m := pick(w.mods, id)
	if m == nil {
		return 0, errVM
	}
	if err := w.room(noRoom); err != nil {
		return 0, err
	}
	ctx := w.v.ctx
	given := map[string]api.Module{}
	var funcs, tables, globals []int // by index in the module
	var host []int                   // of its functions, those the host runs
	memory := -1
	var fromJS wazero.HostModuleBuilder
	for k, i := range m.imports {
		x := w.read(base + int64(k))
		n, exported := int64(uint32(x)), x>>32 == 1
		no := func(why string) error {
			return bad("LinkError", "WebAssembly: the import %s.%s %s", clip(i.module, 60), clip(i.name, 60), why)
		}
		switch i.kind {
		case kFunc:
			f := &wasmFunc{sig: i.sig, name: strconv.Itoa(len(funcs)), js: int(n)}
			at := len(w.funcs)
			if exported {
				if f, at = pick(w.funcs, n), int(n); f == nil {
					return 0, errVM
				}
				if f.sig != i.sig {
					return 0, no("is a function of another type")
				}
			} else {
				w.funcs = append(w.funcs, f)
			}
			if fromJS == nil {
				fromJS = w.runtime().NewHostModuleBuilder("f")
			}
			fromJS.NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(func(_ context.Context, _ api.Module, stack []uint64) {
				if err := w.run(f, stack); err != nil {
					panic(err)
				}
			}), []byte(i.sig.params), []byte(i.sig.results)).Export(strconv.Itoa(len(funcs)))
			funcs, host = append(funcs, at), append(host, at)
		case kTable:
			t := pick(w.tables, n)
			if t == nil {
				return 0, errVM
			}
			now, err := w.tableCall(t, "size")
			if err != nil {
				return 0, err
			}
			if t.typ != i.typ || !i.limits.fits(uint32(now), t.l) {
				return 0, no("is a table of another type or size")
			}
			given[strconv.Itoa(k)] = t.help
			tables = append(tables, int(n))
		case kMemory:
			p := pick(w.mems, n)
			if p == nil {
				return 0, errVM
			}
			if !i.limits.fits(p.size>>16, p.l) {
				return 0, no("is a memory of another size")
			}
			given[strconv.Itoa(k)] = p.mod
			memory = int(n)
		case kGlobal:
			g := pick(w.globals, n)
			if g == nil {
				return 0, errVM
			}
			if g.typ != i.typ || g.mut != i.mutable {
				return 0, no("is a global of another type")
			}
			if g.as == nil {
				var err error
				if g.as, err = w.helper(globalModule(g.typ, g.mut, 0, g.name), g.mod); err != nil {
					return 0, err
				}
			}
			given[strconv.Itoa(k)] = g.as
			globals = append(globals, int(n))
		}
	}
	for _, t := range m.tables[len(tables):] {
		if w.entries += 8 * int64(t.limits.max); w.entries > maxTables {
			return 0, bad("RangeError", "WebAssembly: too many tables")
		}
	}
	if fromJS != nil {
		c, err := fromJS.Compile(ctx)
		if err != nil {
			return 0, bad("LinkError", "WebAssembly: %s", short(err))
		}
		if given["f"], err = w.runtime().InstantiateModule(ctx, c, wazero.NewModuleConfig().WithName("")); err != nil {
			return 0, bad("LinkError", "WebAssembly: %s", short(err))
		}
	}
	var mem *piece
	if m.memory != nil {
		mem = &piece{w: w, l: *m.memory}
		if mem.Reallocate(uint64(m.memory.min)<<16) == nil {
			return 0, bad("RangeError", "WebAssembly: there isn't memory for it")
		}
	}
	made := m.made
	if m.made = nil; made == nil {
		// Each instance has a module of its own (compiled once): that is how
		// function tells two instances' functions apart.
		var err error
		if made, err = w.build(m.code, m.own); err != nil {
			return 0, bad("CompileError", "WebAssembly: %s", short(err))
		}
	}
	mod, err := w.link(made, given, mem)
	if err != nil {
		if strings.Contains(err.Error(), "import") {
			return 0, bad("LinkError", "WebAssembly: %s", short(err))
		}
		return 0, bad("RuntimeError", "WebAssembly: %s", short(err))
	}

	// Everything it can hand out gets its number.
	refs, byIndex := &wasmTable{mod: mod, name: "r", typ: tFunc}, map[uint32]int{}
	defs := mod.ExportedFunctionDefinitions()
	var hostDefs map[string]api.FunctionDefinition
	if given["f"] != nil {
		hostDefs = given["f"].ExportedFunctionDefinitions()
	}
	for at, f := range m.refs {
		if int(f) < len(host) {
			// The import that is this one: a reference to it is to the host's.
			byIndex[f] = host[f]
			w.defs[hostDefs[strconv.Itoa(int(f))]] = host[f]
			if o := w.funcs[host[f]]; o.from == nil {
				o.from, o.at = refs, uint32(at)
			}
			continue
		}
		s, name := m.funcs[f], "f"+strconv.Itoa(int(f))
		byIndex[f] = len(w.funcs)
		w.defs[defs[name]] = byIndex[f]
		w.funcs = append(w.funcs, &wasmFunc{sig: s, name: name[1:], js: -1, from: refs, at: uint32(at),
			fn: &pooled{mod: mod, name: name, size: s.size()}})
	}
	if mem != nil {
		mem.mod, mem.mem = mod, mod.ExportedMemory("m0")
		memory = len(w.mems)
		w.mems = append(w.mems, mem)
	}
	for n := len(tables); n < len(m.tables); n++ {
		tables = append(tables, len(w.tables))
		w.tables = append(w.tables, &wasmTable{mod: mod, name: "t" + strconv.Itoa(n), typ: m.tables[n].typ, l: m.tables[n].limits})
	}
	for n := len(globals); n < len(m.globals); n++ {
		name := "g" + strconv.Itoa(n)
		g := &wasmGlobal{mod: mod, name: name, typ: m.globals[n].typ, mut: m.globals[n].mutable, g: mod.ExportedGlobal(name)}
		// wazero takes the first value a changing global was made with, not
		// the one it has.
		if from := m.globals[n].first; (g.typ == tFunc || g.typ == tExtern) && from >= 0 && from < len(globals) {
			g.g.(api.MutableGlobal).Set(w.globals[globals[from]].g.Get())
		}
		globals = append(globals, len(w.globals))
		w.globals = append(w.globals, g)
	}
	if m.start >= 0 {
		if err := w.run(w.funcs[byIndex[uint32(m.start)]], make([]uint64, 1)); err != nil {
			return 0, w.trap(err)
		}
	}
	out := [][]any{}
	for _, e := range m.exports {
		switch e.kind {
		case kFunc:
			out = append(out, []any{e.name, "function", byIndex[e.index]})
		case kTable:
			t := tables[e.index]
			out = append(out, []any{e.name, "table", t, int(w.tables[t].typ)})
		case kMemory:
			out = append(out, []any{e.name, "memory", memory})
		case kGlobal:
			g := globals[e.index]
			out = append(out, []any{e.name, "global", g, int(w.globals[g].typ), oneIf(w.globals[g].mut)})
		}
	}
	return w.value(out)
}

// link makes an instance of a compiled module with what it was given.
func (w *wasm) link(c wazero.CompiledModule, given map[string]api.Module, mem *piece) (mod api.Module, err error) {
	defer func() {
		if x := recover(); x != nil {
			mod, err = nil, fmt.Errorf("%v", x)
		}
	}()
	ctx := experimental.WithImportResolver(w.v.ctx, func(name string) api.Module { return given[name] })
	if mem != nil {
		ctx = experimental.WithMemoryAllocator(ctx, experimental.MemoryAllocatorFunc(func(_, _ uint64) experimental.LinearMemory { return mem }))
	}
	return w.runtime().InstantiateModule(ctx, c, wazero.NewModuleConfig().WithName("").WithStartFunctions())
}

// helper makes an instance of one of the engine's own small modules, which
// may have one import, from p.
func (w *wasm) helper(code []byte, p api.Module) (api.Module, error) {
	if err := w.room(noRoom); err != nil {
		return nil, err
	}
	c, err := w.build(code, p != nil)
	if err == nil {
		var m api.Module
		if m, err = w.link(c, map[string]api.Module{"p": p}, nil); err == nil {
			return m, nil
		}
	}
	return nil, bad("RangeError", "WebAssembly: %s", short(err))
}

// room says no when the plugin holds too much outside the sandbox: each
// instance and each call inside another takes some.
func (w *wasm) room(why string) error {
	if w.v.spare(false) {
		return nil
	}
	for _, f := range w.funcs {
		if f.fn != nil {
			f.fn.idle = nil // stacks kept for the next calls
		}
	}
	if w.v.spare(true) {
		return nil
	}
	return bad("RangeError", "%s", why)
}

const noRoom = "WebAssembly: there isn't memory for it"

// --- Calls ---

// trap is err as JavaScript gets it.
func (w *wasm) trap(err error) error {
	var p *problem
	switch {
	case errors.Is(err, errThrown), errors.Is(err, errVM):
		return err
	case errors.As(err, &p):
		return p
	case strings.Contains(err.Error(), "stack overflow"):
		return bad("RangeError", "Maximum call stack size exceeded")
	}
	return bad("RuntimeError", "%s", short(err))
}

// call runs a function for JavaScript: what it takes is in the slots from
// base, and there it leaves what it gives.
func (w *wasm) call(id, base int64) error {
	f := pick(w.funcs, id)
	if f == nil {
		return errVM
	}
	var few [8]uint64
	stack := few[:]
	if n := f.sig.size(); n > len(few) {
		stack = make([]uint64, n)
	}
	var err error
	for i := range len(f.sig.params) {
		if stack[i], err = w.load(f.sig.params[i], base+int64(i)); err != nil {
			return err
		}
	}
	if err := w.run(f, stack); err != nil {
		return w.trap(err)
	}
	for i := range len(f.sig.results) {
		if err := w.store(f.sig.results[i], base+int64(i), stack[i]); err != nil {
			return err
		}
	}
	return nil
}

// run runs a function with its inputs in stack, and leaves its results
// there.
func (w *wasm) run(f *wasmFunc, stack []uint64) error {
	if w.nested >= maxNested {
		return bad("RangeError", "Maximum call stack size exceeded")
	}
	if err := w.room("Maximum call stack size exceeded"); err != nil {
		return err
	}
	w.nested++
	defer func() { w.nested-- }()
	if f.fn == nil {
		return w.script(f, stack)
	}
	h := f.fn.take()
	copy(h.stack, stack)
	err := h.fn.CallWithStack(w.v.ctx, h.stack)
	copy(stack, h.stack)
	f.fn.idle = append(f.fn.idle, h)
	return err
}

// script runs one of JavaScript's functions for a module. JavaScript says,
// in the first slot, from which one on they are free.
func (w *wasm) script(f *wasmFunc, stack []uint64) error {
	if w.v.tick() {
		return errVM
	}
	base := int64(uint32(w.read(0)))
	if base+int64(max(len(f.sig.params), len(f.sig.results))) > slotCount {
		return bad("RangeError", "Maximum call stack size exceeded")
	}
	for i := range len(f.sig.params) {
		if err := w.store(f.sig.params[i], base+int64(i), stack[i]); err != nil {
			return err
		}
	}
	mem := w.v.mod.Memory()
	mem.WriteUint64Le(w.v.slot+8, uint64(uint32(f.js)))
	mem.WriteUint64Le(w.v.slot+16, uint64(uint32(base)))
	x, err := w.v.call("JS_Call", w.v.js, w.enter, w.v.undef, 2, uint64(w.v.slot+8))
	if err != nil {
		return err
	}
	if x == jsException {
		return errThrown
	}
	for i := range len(f.sig.results) {
		if stack[i], err = w.load(f.sig.results[i], base+int64(i)); err != nil {
			return err
		}
	}
	return nil
}

// --- Memories, tables and globals ---

func (w *wasm) newMemory(l limitsOf) (int64, error) {
	if err := w.room(noRoom); err != nil {
		return 0, err
	}
	p := &piece{w: w, l: l}
	if p.Reallocate(uint64(l.min)<<16) == nil {
		return 0, bad("RangeError", "WebAssembly.Memory: there isn't memory for it")
	}
	c, err := w.build(memoryModule(l), false)
	if err == nil {
		p.mod, err = w.link(c, nil, p)
	}
	if err != nil {
		return 0, bad("RangeError", "WebAssembly.Memory: %s", short(err))
	}
	p.mem = p.mod.ExportedMemory("m0")
	w.mems = append(w.mems, p)
	return int64(len(w.mems) - 1), nil
}

func (w *wasm) buffer(id int64) (uint64, error) {
	p := pick(w.mems, id)
	if p == nil {
		return 0, errVM
	}
	if p.buffer == 0 {
		at := p.at
		if p.room == 0 {
			at = w.slots // a place, of no length
		}
		x, err := w.v.call("JS_NewArrayBuffer", w.v.js, uint64(at), uint64(p.size), 0, 0, 0, 0)
		if err != nil {
			return 0, err
		}
		if x == jsException {
			return 0, errThrown
		}
		p.buffer = x
	}
	return w.v.call("JS_DupValue", w.v.js, p.buffer)
}

func (w *wasm) growMemory(id, n int64) (int64, error) {
	p := pick(w.mems, id)
	if p == nil {
		return 0, errVM
	}
	most := int64(65536)
	if p.l.hasMax {
		most = int64(p.l.max)
	}
	if n < 0 || int64(p.size>>16)+n > most {
		return 0, bad("RangeError", "WebAssembly.Memory.grow: over its most")
	}
	was, ok := p.mem.Grow(uint32(n))
	if !ok {
		return 0, bad("RangeError", "WebAssembly.Memory.grow: there isn't memory for it")
	}
	p.drop() // even when it grew by nothing
	return int64(was), nil
}

func (w *wasm) newTable(typ byte, l limitsOf, init int64) (int64, error) {
	given := l
	if !l.hasMax || l.max > maxTable {
		l.max, l.hasMax = maxTable, true
	}
	if w.entries += 8 * int64(l.max); w.entries > maxTables || l.min > l.max || typ != tFunc && typ != tExtern {
		return 0, bad("RangeError", "WebAssembly.Table: too large")
	}
	x := uint64(0)
	if init >= 0 {
		var err error
		if x, err = w.load(typ, init); err != nil {
			return 0, err
		}
	}
	start := l
	if x != 0 {
		start.min = 0 // grown from nothing, each entry is x
	}
	mod, err := w.helper(tableModule(typ, start, ""), nil)
	if err != nil {
		return 0, err
	}
	t := &wasmTable{mod: mod, name: "x", typ: typ, l: given, help: mod}
	if x != 0 {
		if _, err := w.tableCall(t, "grow", x, uint64(l.min)); err != nil {
			return 0, err
		}
	}
	w.tables = append(w.tables, t)
	return int64(len(w.tables) - 1), nil
}

func (w *wasm) tableCall(t *wasmTable, name string, a ...uint64) (uint64, error) {
	if t.help == nil {
		var err error
		if t.help, err = w.helper(tableModule(t.typ, limitsOf{}, t.name), t.mod); err != nil {
			return 0, err
		}
	}
	f := t.fns[name]
	if f == nil {
		if t.fns == nil {
			t.fns = map[string]*pooled{}
		}
		f = &pooled{mod: t.help, name: name, size: 2}
		t.fns[name] = f
	}
	x, err := f.call(w.v.ctx, a...)
	if err != nil {
		return 0, bad("RangeError", "WebAssembly.Table.%s: %s", name, short(err))
	}
	return x, nil
}

func (w *wasm) table(op, id, i, base int64) (int64, error) {
	t := pick(w.tables, id)
	if t == nil {
		return 0, errVM
	}
	size, err := w.tableCall(t, "size")
	if err != nil {
		return 0, err
	}
	switch {
	case op == opTableSize:
		return int64(uint32(size)), nil
	case op != opTableGrow && (i < 0 || i >= int64(uint32(size))):
		return 0, bad("RangeError", "WebAssembly.Table: there is no entry %d", i)
	case op == opTableGet:
		x, err := w.tableCall(t, "get", uint64(i))
		if err != nil {
			return 0, err
		}
		return 0, w.store(t.typ, base, x)
	}
	x, err := w.load(t.typ, base)
	if err != nil {
		return 0, err
	}
	if op == opTableSet {
		_, err := w.tableCall(t, "set", uint64(i), x)
		return 0, err
	}
	if i < 0 || i > maxTable {
		return 0, bad("RangeError", "WebAssembly.Table.grow: too large")
	}
	was, err := w.tableCall(t, "grow", x, uint64(i))
	if err != nil {
		return 0, err
	}
	if uint32(was) == math.MaxUint32 {
		return 0, bad("RangeError", "WebAssembly.Table.grow: over its most")
	}
	return int64(uint32(was)), nil
}

func (w *wasm) newGlobal(typ byte, mut bool, base int64) (int64, error) {
	x, err := w.load(typ, base)
	if err != nil {
		return 0, err
	}
	mod, err := w.helper(globalModule(typ, mut, x, ""), nil)
	if err != nil {
		return 0, err
	}
	g := &wasmGlobal{mod: mod, name: "x", typ: typ, mut: mut, g: mod.ExportedGlobal("x"), as: mod}
	if typ == tFunc || typ == tExtern {
		g.g.(api.MutableGlobal).Set(x)
	}
	w.globals = append(w.globals, g)
	return int64(len(w.globals) - 1), nil
}

func (w *wasm) global(op, id, base int64) error {
	g := pick(w.globals, id)
	if g == nil {
		return errVM
	}
	if op == opGlobalGet {
		return w.store(g.typ, base, g.g.Get())
	}
	x, err := w.load(g.typ, base)
	if err != nil {
		return err
	}
	m, ok := g.g.(api.MutableGlobal)
	if !ok || !g.mut {
		return bad("TypeError", "WebAssembly.Global: it can't be changed")
	}
	m.Set(x)
	return nil
}

// live is the number of every JavaScript value a module still holds. Only
// asked while none runs: then they are all in tables and globals.
func (w *wasm) live() (uint64, error) {
	seen := map[uint32]bool{}
	for _, t := range w.tables {
		if t.typ != tExtern {
			continue
		}
		size, err := w.tableCall(t, "size")
		if err != nil {
			return 0, err
		}
		for i := range uint32(size) {
			x, err := w.tableCall(t, "get", uint64(i))
			if err != nil {
				return 0, err
			}
			seen[uint32(x)] = true
		}
	}
	for _, g := range w.globals {
		if g.typ == tExtern {
			seen[uint32(g.g.Get())] = true
		}
	}
	b := make([]byte, 0, 4*len(seen))
	for x := range seen {
		b = binary.LittleEndian.AppendUint32(b, x)
	}
	return w.copied(b)
}
