package plugin

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"unicode/utf8"
)

// WebAssembly's binary form, as much of it as wasm.go needs: what a module
// imports and exports, the same module with names of the engine's own, and
// the few tiny modules the engine makes itself. wazero checks each module
// before it runs, so a mistake here refuses a module, and no more.

const (
	tI32, tI64, tF32, tF64 = 0x7f, 0x7e, 0x7d, 0x7c
	tV128, tFunc, tExtern  = 0x7b, 0x70, 0x6f

	kFunc, kTable, kMemory, kGlobal = 0, 1, 2, 3

	maxTable   = 1 << 20 // entries of one table, when a module sets no less
	maxModules = 1000    // of a module: imports, tables and globals each at most 100 times this
)

var errBinary = errors.New("it isn't a WebAssembly module, or is cut short")

// sig is a function's type: its parameters' and results' types, one byte
// each.
type sig struct{ params, results string }

type limitsOf struct {
	min    uint32
	max    uint32
	hasMax bool
}

type importOf struct {
	module, name string
	kind         byte
	sig          sig      // a function
	typ          byte     // a table or a global
	mutable      bool     // a global
	first        int      // a global of its own: the global its first value is, or -1
	limits       limitsOf // a table or a memory
}

// changes says whether a global is one that can change to the engine. Those
// that hold a reference always are: no constant could give them their first
// value. That one never changes, where a module says so, is seen to above.
func (g importOf) changes() bool { return g.mutable || g.typ == tFunc || g.typ == tExtern }

type exportOf struct {
	name  string
	kind  byte
	index uint32
}

type custom struct {
	name string
	data []byte
}

// binary is what a module says about itself.
type binaryModule struct {
	types   []sig
	imports []importOf
	exports []exportOf
	customs []custom
	funcs   []sig      // by index, the imported ones first, like the rest
	tables  []importOf // kind, typ and limits only
	memory  *limitsOf  // its own; nil when it has none or imports one
	memIn   int        // the import that is its memory, or -1
	globals []importOf // typ and mutable only
	start   int        // the function to run first, or -1
	refs    []uint32   // every function it can hand out: exported or in a table
	odd     bool       // it fills a table with what a global holds

	sections []section
}

type section struct {
	id   byte
	data []byte
}

// reader reads b; once something is wrong it stays wrong.
type reader struct {
	b   []byte
	bad bool
}

func (r *reader) byte() byte {
	if len(r.b) == 0 {
		r.bad = true
		return 0
	}
	c := r.b[0]
	r.b = r.b[1:]
	return c
}

func (r *reader) bytes(n uint32) []byte {
	if uint64(n) > uint64(len(r.b)) {
		r.bad, r.b = true, nil
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) u32() uint32 {
	n := uint64(0)
	for i := 0; i < 5; i++ {
		c := r.byte()
		n |= uint64(c&0x7f) << (7 * i)
		if c&0x80 == 0 {
			if n > math.MaxUint32 {
				r.bad = true
			}
			return uint32(n)
		}
	}
	r.bad = true
	return 0
}

// skipInt passes over a signed number.
func (r *reader) skipInt() {
	for i := 0; i < 10; i++ {
		if r.byte()&0x80 == 0 {
			return
		}
	}
	r.bad = true
}

func (r *reader) name() string {
	b := r.bytes(r.u32())
	if !utf8.Valid(b) {
		r.bad = true
	}
	return string(b)
}

func (r *reader) limits() (l limitsOf) {
	switch flag := r.byte(); flag {
	case 0, 1:
		l.min = r.u32()
		if l.hasMax = flag == 1; l.hasMax {
			l.max = r.u32()
		}
	default: // shared, or 64-bit
		r.bad = true
	}
	return l
}

func (r *reader) refType() byte {
	t := r.byte()
	if t != tFunc && t != tExtern {
		r.bad = true
	}
	return t
}

func (r *reader) valType() byte {
	t := r.byte()
	if t < tV128 && t != tFunc && t != tExtern || t > tI32 {
		r.bad = true
	}
	return t
}

// constant passes over a constant expression; f gets each function in it.
// Its answer is the global it is taken from, or -1.
func (r *reader) constant(f func(uint32)) int {
	global := -1
	for !r.bad {
		switch r.byte() {
		case 0x0b:
			return global
		case 0x41, 0x42:
			r.skipInt()
		case 0x43:
			r.bytes(4)
		case 0x44:
			r.bytes(8)
		case 0x23:
			global = int(r.u32())
		case 0xd0:
			r.byte()
		case 0xd2:
			f(r.u32())
		case 0xfd:
			if r.u32() != 12 {
				r.bad = true
			}
			r.bytes(16)
		default:
			r.bad = true
		}
	}
	return -1
}

// count reads how many items follow; each has at least one byte.
func (r *reader) count() int {
	n := r.u32()
	if uint64(n) > uint64(len(r.b)) {
		r.bad = true
	}
	if r.bad {
		return 0
	}
	return int(n)
}

var sectionOrder = []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 12, 10, 11}

const wasmHeader = "\x00asm\x01\x00\x00\x00"

func readModule(b []byte) (*binaryModule, error) {
	if len(b) < 8 || string(b[:8]) != wasmHeader {
		return nil, errBinary
	}
	m := &binaryModule{start: -1, memIn: -1}
	r := &reader{b: b[8:]}
	seen := map[uint32]bool{}
	ref := func(f uint32) {
		if !seen[f] {
			seen[f] = true
			m.refs = append(m.refs, f)
		}
	}
	last := -1
	for len(r.b) > 0 && !r.bad {
		id := r.byte()
		data := r.bytes(r.u32())
		if r.bad {
			break
		}
		s := &reader{b: data}
		if id == 0 {
			name := s.name()
			if s.bad {
				return nil, errBinary
			}
			m.customs = append(m.customs, custom{name, s.b})
			continue
		}
		if at := slices.Index(sectionOrder, id); at <= last {
			return nil, errBinary
		} else {
			last = at
		}
		m.sections = append(m.sections, section{id, data})
		if id > 9 { // code and data: only wazero reads those
			continue
		}
		if id == 8 {
			m.start = int(s.u32())
			ref(uint32(m.start))
		} else {
			for range s.count() {
				m.item(id, s, ref)
			}
		}
		if s.bad || len(s.b) != 0 {
			return nil, errBinary
		}
	}
	if r.bad {
		return nil, errBinary
	}
	names := map[string]bool{}
	for _, e := range m.exports {
		n := map[byte]int{kFunc: len(m.funcs), kTable: len(m.tables), kGlobal: len(m.globals)}[e.kind]
		if e.kind == kMemory && (m.memory != nil || m.memIn >= 0) {
			n = 1
		}
		switch {
		case int64(e.index) >= int64(n):
			return nil, fmt.Errorf("its export %q isn't in it", clip(e.name, 60))
		case names[e.name]:
			return nil, fmt.Errorf("it exports %q twice", clip(e.name, 60))
		}
		names[e.name] = true
		if e.kind == kFunc {
			ref(e.index)
		}
	}
	if m.odd {
		return nil, errors.New("it fills a table from a global, which this engine can't do")
	}
	if m.start >= 0 && (m.start >= len(m.funcs) || m.funcs[m.start] != sig{}) {
		return nil, errors.New("its start function isn't one without inputs and results")
	}
	for _, f := range m.refs {
		if int64(f) >= int64(len(m.funcs)) {
			return nil, errBinary
		}
	}
	if len(m.imports) > 100*maxModules || len(m.tables) > 1000 || len(m.globals) > 100*maxModules {
		return nil, errors.New("it has too many imports, tables or globals")
	}
	slices.Sort(m.refs)
	return m, nil
}

// item reads one item of a section.
func (m *binaryModule) item(id byte, s *reader, ref func(uint32)) {
	if s.bad {
		return
	}
	typeOf := func(i uint32) sig {
		if int64(i) >= int64(len(m.types)) {
			s.bad = true
			return sig{}
		}
		return m.types[i]
	}
	switch id {
	case 1:
		if s.byte() != 0x60 {
			s.bad = true
			return
		}
		var t sig
		for _, to := range []*string{&t.params, &t.results} {
			list := make([]byte, 0, 4)
			for range s.count() {
				list = append(list, s.valType())
			}
			*to = string(list)
		}
		m.types = append(m.types, t)
	case 2:
		i := importOf{module: s.name(), name: s.name(), kind: s.byte()}
		switch i.kind {
		case kFunc:
			i.sig = typeOf(s.u32())
			m.funcs = append(m.funcs, i.sig)
		case kTable:
			i.typ, i.limits = s.refType(), s.limits()
			m.tables = append(m.tables, i)
		case kMemory:
			if m.memIn >= 0 {
				s.bad = true
			}
			i.limits, m.memIn = s.limits(), len(m.imports)
		case kGlobal:
			i.typ, i.mutable = s.valType(), s.byte() == 1
			m.globals = append(m.globals, i)
		default:
			s.bad = true
		}
		m.imports = append(m.imports, i)
	case 3:
		m.funcs = append(m.funcs, typeOf(s.u32()))
	case 4:
		t := importOf{kind: kTable, typ: s.refType(), limits: s.limits()}
		if !t.limits.hasMax || t.limits.max > maxTable {
			t.limits.max, t.limits.hasMax = max(maxTable, t.limits.min), true
		}
		m.tables = append(m.tables, t)
	case 5:
		if m.memory != nil || m.memIn >= 0 {
			s.bad = true
		}
		l := s.limits()
		m.memory = &l
	case 6:
		g := importOf{kind: kGlobal, typ: s.valType()}
		at := s.b
		g.mutable = s.byte() == 1
		if !s.bad && at[0] == 0 {
			at[0] = oneIf(g.changes())
		}
		g.first = s.constant(ref)
		m.globals = append(m.globals, g)
	case 7:
		m.exports = append(m.exports, exportOf{s.name(), s.byte(), s.u32()})
	case 9:
		flag := s.u32()
		if flag > 7 {
			s.bad = true
			return
		}
		if flag&1 == 0 { // it fills a table
			if flag&2 != 0 {
				s.u32()
			}
			s.constant(ref)
		}
		if flag&3 != 0 {
			s.byte() // what it holds
		}
		for range s.count() {
			if flag&4 != 0 {
				m.odd = m.odd || s.constant(ref) >= 0
			} else {
				ref(s.u32())
			}
		}
	}
}

// renamed is the module as the engine runs it. Its functions come from a
// module f, its import number n from a module n. It exports, under the
// engine's names, every function it can hand out (f7), its tables (t0),
// memory (m0) and globals (g0), and a table r of those functions, so that
// one found in a table or passed on is known again. What its own start
// function would do is left to the engine.
func (m *binaryModule) renamed() []byte {
	out := []byte(wasmHeader)
	put := func(id byte, data []byte) {
		out = append(out, id)
		out = append(binary.AppendUvarint(out, uint64(len(data))), data...)
	}
	made := map[byte]func() []byte{
		2: func() []byte {
			b, funcs := binary.AppendUvarint(nil, uint64(len(m.imports))), 0
			for n, i := range m.imports {
				switch i.kind {
				case kFunc:
					b = append(appendName(appendName(b, "f"), strconv.Itoa(funcs)), kFunc)
					b = binary.AppendUvarint(b, uint64(slices.Index(m.types, i.sig)))
					funcs++
				case kTable:
					b = append(appendName(appendName(b, strconv.Itoa(n)), "x"), kTable, i.typ)
					b = i.limits.append(b)
				case kMemory:
					b = append(appendName(appendName(b, strconv.Itoa(n)), "m0"), kMemory)
					b = i.limits.append(b)
				case kGlobal:
					b = append(appendName(appendName(b, strconv.Itoa(n)), "x"), kGlobal, i.typ, oneIf(i.changes()))
				}
			}
			return b
		},
		4: func() []byte {
			own := m.tables[m.imported(kTable):]
			b := binary.AppendUvarint(nil, uint64(len(own)+1))
			for _, t := range own {
				b = t.limits.append(append(b, t.typ))
			}
			n := uint32(len(m.refs))
			return limitsOf{n, n, true}.append(append(b, tFunc))
		},
		7: func() []byte {
			b, n := []byte{}, 0
			export := func(name string, kind byte, index int) {
				b = binary.AppendUvarint(append(appendName(b, name), kind), uint64(index))
				n++
			}
			for _, f := range m.refs {
				export("f"+strconv.Itoa(int(f)), kFunc, int(f))
			}
			for i := range m.tables {
				export("t"+strconv.Itoa(i), kTable, i)
			}
			export("r", kTable, len(m.tables))
			if m.memory != nil || m.memIn >= 0 {
				export("m0", kMemory, 0)
			}
			for i := range m.globals {
				export("g"+strconv.Itoa(i), kGlobal, i)
			}
			return append(binary.AppendUvarint(nil, uint64(n)), b...)
		},
		9: func() []byte {
			var had reader
			for _, s := range m.sections {
				if s.id == 9 {
					had.b = s.data
				}
			}
			n := uint32(0)
			if len(had.b) > 0 {
				n = had.u32()
			}
			b := append(binary.AppendUvarint(nil, uint64(n)+1), had.b...)
			b = binary.AppendUvarint(append(b, 2), uint64(len(m.tables)))
			b = append(b, 0x41, 0, 0x0b, 0)
			b = binary.AppendUvarint(b, uint64(len(m.refs)))
			for _, f := range m.refs {
				b = binary.AppendUvarint(b, uint64(f))
			}
			return b
		},
	}
	at := 0
	fill := func(to int) {
		for ; at < to; at++ {
			id := sectionOrder[at]
			if f := made[id]; f != nil && (id != 2 || len(m.imports) > 0) {
				put(id, f())
			}
		}
	}
	for _, s := range m.sections {
		if made[s.id] != nil || s.id == 8 {
			continue
		}
		fill(slices.Index(sectionOrder, s.id))
		put(s.id, s.data)
	}
	fill(len(sectionOrder))
	return out
}

// imported is how many things of a kind come from outside.
func (m *binaryModule) imported(kind byte) (n int) {
	for _, i := range m.imports {
		if i.kind == kind {
			n++
		}
	}
	return n
}

func oneIf(b bool) byte {
	if b {
		return 1
	}
	return 0
}

func appendName(b []byte, s string) []byte {
	return append(binary.AppendUvarint(b, uint64(len(s))), s...)
}

func (l limitsOf) append(b []byte) []byte {
	b = binary.AppendUvarint(append(b, oneIf(l.hasMax)), uint64(l.min))
	if l.hasMax {
		b = binary.AppendUvarint(b, uint64(l.max))
	}
	return b
}

// makeModule puts sections together: an id, then how many items it has and
// the items.
func makeModule(sections ...any) []byte {
	out := []byte(wasmHeader)
	for i := 0; i < len(sections); i += 3 {
		body := append([]byte{byte(sections[i+1].(int))}, sections[i+2].(string)...)
		out = binary.AppendUvarint(append(out, byte(sections[i].(int))), uint64(len(body)))
		out = append(out, body...)
	}
	return out
}

func named(s string) string { return string(appendName(nil, s)) }

// tableModule is a table of the engine's own (from "") or another module's
// table by that name, exported as x, and what JavaScript does with one:
//
//	size () -> i32, get (i32) -> t, set (i32, t), grow (t, i32) -> i32
func tableModule(typ byte, l limitsOf, from string) []byte {
	t := string([]byte{typ})
	table := t + string(l.append(nil))
	s := []any{1, 4, "\x60\x00\x01\x7f" + "\x60\x01\x7f\x01" + t + "\x60\x02\x7f" + t + "\x00" + "\x60\x02" + t + "\x7f\x01\x7f"}
	if from != "" {
		s = append(s, 2, 1, named("p")+named(from)+"\x01"+t+"\x00\x00")
	}
	s = append(s, 3, 4, "\x00\x01\x02\x03")
	if from == "" {
		s = append(s, 4, 1, table)
	}
	return makeModule(append(s,
		7, 5, named("x")+"\x01\x00"+named("size")+"\x00\x00"+named("get")+"\x00\x01"+named("set")+"\x00\x02"+named("grow")+"\x00\x03",
		10, 4, "\x05\x00\xfc\x10\x00\x0b"+"\x06\x00\x20\x00\x25\x00\x0b"+"\x08\x00\x20\x00\x20\x01\x26\x00\x0b"+"\x09\x00\x20\x00\x20\x01\xfc\x0f\x00\x0b")...)
}

// globalModule is a global of the engine's own holding v (null, for a
// reference), or another module's by that name, exported as x.
func globalModule(typ byte, mutable bool, v uint64, from string) []byte {
	t := string([]byte{typ, oneIf(importOf{typ: typ, mutable: mutable}.changes())})
	x := named("x") + "\x03\x00"
	if from != "" {
		return makeModule(2, 1, named("p")+named(from)+"\x03"+t, 7, 1, x)
	}
	var is []byte
	switch typ {
	case tI32:
		is = appendInt([]byte{0x41}, int64(int32(v)))
	case tI64:
		is = appendInt([]byte{0x42}, int64(v))
	case tF32:
		is = binary.LittleEndian.AppendUint32([]byte{0x43}, uint32(v))
	case tF64:
		is = binary.LittleEndian.AppendUint64([]byte{0x44}, v)
	default:
		is = []byte{0xd0, typ}
	}
	return makeModule(6, 1, t+string(is)+"\x0b", 7, 1, x)
}

func memoryModule(l limitsOf) []byte {
	return makeModule(5, 1, string(l.append(nil)), 7, 1, named("m0")+"\x02\x00")
}

// hookModule puts the host's function of that name, which has these types,
// in QuickJS's own table of functions, where C code can call it, and gives
// its place there:
//
//	(module
//	  (type (func ...))
//	  (type (func (result i32)))
//	  (import "plugin" "__indirect_function_table" (table 0 funcref))
//	  (import "batiyao" name (func (type 0)))
//	  (func (type 0) (call 0 (local.get 0) ...))
//	  (func (export "add") (type 1) (table.grow (ref.func 1) (i32.const 1)))
//	  (elem declare func 1))
func hookModule(name, params, result string) []byte {
	pass := "\x00"
	for i := range params {
		pass += "\x20" + string(rune(i))
	}
	pass += "\x10\x00\x0b"
	return makeModule(
		1, 2, "\x60"+named(params)+named(result)+"\x60\x00\x01\x7f",
		2, 2, named("plugin")+named("__indirect_function_table")+"\x01\x70\x00\x00"+named("batiyao")+named(name)+"\x00\x00",
		3, 2, "\x00\x01",
		7, 1, named("add")+"\x00\x02",
		9, 1, "\x03\x00\x01\x01",
		10, 2, named(pass)+"\x09\x00\xd2\x01\x41\x01\xfc\x0f\x00\x0b")
}

// appendInt appends a signed number.
func appendInt(b []byte, n int64) []byte {
	for {
		c := byte(n & 0x7f)
		n >>= 7
		if n == 0 && c&0x40 == 0 || n == -1 && c&0x40 != 0 {
			return append(b, c)
		}
		b = append(b, c|0x80)
	}
}
