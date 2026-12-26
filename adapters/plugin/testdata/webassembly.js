// What WebAssembly does, case by case: each says what it saw. A browser and
// the engine must say the same. The expected answers, in webassembly.json,
// are Node's:
//
//   node webassembly.js > webassembly.json
(() => {
  'use strict';
  // --- A small assembler ---
  const I32 = 0x7f, I64 = 0x7e, F32 = 0x7d, F64 = 0x7c, FUNC = 0x70, EXT = 0x6f;
  const u = (n) => { const o = []; do { let b = n & 0x7f; n = Math.floor(n / 128); if (n) b |= 0x80; o.push(b); } while (n); return o; };
  const s = (n) => { n = BigInt(n); const o = []; for (;;) { const b = Number(n & 0x7fn); n >>= 7n; if ((n === 0n && !(b & 0x40)) || (n === -1n && b & 0x40)) { o.push(b); return o; } o.push(b | 0x80); } };
  const str = (x) => { const b = [...new TextEncoder().encode(x)]; return [...u(b.length), ...b]; };
  const vec = (l) => [...u(l.length), ...l.flat()];
  const lim = (min, max) => (max === undefined ? [0, ...u(min)] : [1, ...u(min), ...u(max)]);
  const SEC = { types: 1, imports: 2, funcs: 3, tables: 4, mems: 5, globals: 6, exports: 7, start: 8, elems: 9, dataCount: 12, code: 10, datas: 11 };
  const bin = (m) => {
    const out = [0, 97, 115, 109, 1, 0, 0, 0];
    for (const [k, id] of Object.entries(SEC)) {
      if (m[k] === undefined) continue;
      const b = typeof m[k] === 'number' ? u(m[k]) : vec(m[k].map((x) => (typeof x === 'number' ? u(x) : x)));
      out.push(id, ...u(b.length), ...b);
    }
    for (const [name, data] of m.custom ?? []) { const b = [...str(name), ...data]; out.push(0, ...u(b.length), ...b); }
    return new Uint8Array(out);
  };
  const fn = (p, r) => [0x60, ...vec(p), ...vec(r)];
  const body = (locals, ...code) => { const b = [...vec(locals), ...code.flat(3), 0x0b]; return [...u(b.length), ...b]; };
  const ex = (name, kind, n) => [...str(name), kind, ...u(n)];
  const im = (mod, name, kind, ...d) => [...str(mod), ...str(name), kind, ...d.flat()];
  const get = (n) => [0x20, ...u(n)], call = (n) => [0x10, ...u(n)], i32c = (n) => [0x41, ...s(n)], i64c = (n) => [0x42, ...s(n)];
  // One function, exported as f.
  const one = (p, r, code, more = {}) => bin({ types: [fn(p, r)], funcs: [0], exports: [ex('f', 0, 0), ...(more.ex ?? [])], code: [body(more.locals ?? [], code)], ...more, ex: undefined, locals: undefined });
  const run = (b, imports) => new WebAssembly.Instance(new WebAssembly.Module(b), imports).exports;
  const show = (v) => {
    if (v === undefined || v === null) return String(v);
    if (typeof v === 'bigint') return v + 'n';
    if (Object.is(v, -0)) return '-0';
    if (Array.isArray(v)) return '[' + v.map(show).join(', ') + ']';
    if (typeof v === 'function') return `function ${v.name}/${v.length}`;
    if (typeof v === 'object') return Object.prototype.toString.call(v);
    return JSON.stringify(v) ?? String(v);
  };
  const say = (f) => { try { return show(f()); } catch (e) { return '! ' + (e?.name ?? show(e)); } };
  const bytes = (b) => [...new Uint8Array(b)].join(' ');

  const cases = {
    'numbers in and out'() {
      const add = run(one([I32, I32], [I32], [get(0), get(1), 0x6a])).f;
      const big = run(one([I64, I64], [I64], [get(0), get(1), 0x7c])).f;
      const f32 = run(one([F32], [F32], get(0))).f, f64 = run(one([F64], [F64], get(0))).f;
      return [say(() => add(2, 3)), say(() => add('5', { valueOf: () => 3 })), say(() => add()), say(() => add(1, 2, 3)), say(() => add(2 ** 31, 0)), say(() => add(2 ** 32 + 7.9, -1.5)), say(() => add(NaN, Infinity)),
        say(() => add(1n, 2)), say(() => add(Symbol(), 2)), say(() => add({ valueOf() { throw new RangeError('x'); } }, 2)),
        say(() => big(2n, 3n)), say(() => big(2n ** 63n, 0n)), say(() => big(2n ** 64n + 1n, -5n)), say(() => big(1, 2n)), say(() => big('12', true)), say(() => big()), 
        f32(0.1), f32(1e300), show(f32(-0)), f32('NaN'), f32(16777217), f64(0.1), show(f64(-0)), f64(), f64(5e-324), f64(-1.7976931348623157e308)].join(' | ');
    },
    'functions as objects'() {
      const e = run(bin({ types: [fn([I32, F64], [I32]), fn([], [])], funcs: [1, 0], exports: [ex('b', 0, 1), ex('again', 0, 1), ex('', 0, 0), ex('é"\\', 0, 0), ex('__proto__', 0, 0)], code: [body([]), body([], get(0))] }));
      return [show(e.b), e.b === e.again, show(e['']), show(e['é"\\']), Object.keys(e).join(), Object.isFrozen(e), Object.getPrototypeOf(e), say(() => { e.b = 1; }), say(() => new e.b(1, 2)), typeof e.b.prototype, e.b instanceof Function,
        Object.prototype.toString.call(e)].join(' | ');
    },
    'many results'() {
      const e = run(bin({ types: [fn([I32, I64, F64], [F64, I64, I32]), fn([], [I32, I64])], imports: [im('m', 'f', 0, 1)], funcs: [0, 1], exports: [ex('turn', 0, 1), ex('ask', 0, 2)], code: [body([], get(2), get(1), get(0)), body([], call(0))] }), { m: { f: () => next } });
      let next = [1, 2n];
      const out = [show(e.turn(1, 2n, 3.5)), say(() => e.ask())];
      for (next of [new Set([7, 8n]), [1], [1, 2n, 3], 5, undefined, [1, 2], 'ab', { *[Symbol.iterator]() { yield 4; yield 5n; } }]) out.push(say(() => e.ask()));
      return out.join(' | ');
    },
    'newer instructions'() {
      const f = (p, r, ...c) => run(one([p], [r], [get(0), ...c])).f;
      return [f(I32, I32, 0xc0)(200), f(I32, I32, 0xc1)(40000), f(I64, I64, 0xc4)(2n ** 31n), ...[NaN, Infinity, -Infinity, 3.99, -3.99].map((x) => [f(F64, I32, 0xfc, 2)(x), f(F64, I32, 0xfc, 3)(x), f(F64, I64, 0xfc, 6)(x), f(F64, I64, 0xfc, 7)(x)].join())].join(' | ');
    },
    'traps'() {
      const div = run(one([I32, I32], [I32], [get(0), get(1), 0x6d])).f, cut = run(one([F64], [I32], [get(0), 0xaa])).f;
      const mem = run(one([I32], [I32], [get(0), 0x28, 2, 0], { mems: [lim(1)] })).f;
      const e = run(bin({ types: [fn([], []), fn([I32], [])], funcs: [0, 1, 0], tables: [[FUNC, ...lim(3)]], exports: [ex('stop', 0, 0), ex('at', 0, 1), ex('deep', 0, 2)], elems: [[0, ...i32c(0), 0x0b, ...vec([0, 1])]],
        code: [body([], 0), body([], get(0), 0x11, 0, 0), body([], call(2), call(2))] }));
      return [say(() => div(1, 0)), say(() => div(-(2 ** 31), -1)), say(() => cut(NaN)), say(() => cut(1e20)), say(() => mem(65532)), say(() => mem(65533)), say(() => mem(-1)), say(() => e.stop()),
        say(() => e.at(1)), say(() => e.at(2)), say(() => e.at(3)), say(() => e.at(-1)), say(() => e.deep()), say(() => div(7, 2))].join(' | ');
    },
    'exceptions go through'() {
      const mine = { mine: 1 };
      let what;
      const e = run(bin({ types: [fn([], [])], imports: [im('m', 'f', 0, 0)], funcs: [0], exports: [ex('f', 0, 1)], code: [body([], call(0))] }), { m: { f() { throw what; } } });
      const out = [];
      for (what of [mine, new TypeError('t'), undefined, null, 5]) { try { e.f(); out.push('no'); } catch (x) { out.push(x === what); } }
      return out.join();
    },
    'calls inside calls'() {
      let e, most = 0;
      const seen = [];
      const down = (n, big) => { most = Math.max(most, n); if (n === 50) seen.push(e.mem.buffer.byteLength, e.grow(1), e.mem.buffer.byteLength); return n < 100 ? e.f(n + 1, big + 1n) : big; };
      e = run(bin({ types: [fn([I32, I64], [I64]), fn([I32], [I32])], imports: [im('m', 'f', 0, 0)], funcs: [0, 1], mems: [lim(1)], exports: [ex('f', 0, 1), ex('grow', 0, 2), ex('mem', 2, 0)],
        code: [body([], get(0), get(1), call(0), get(1), 0x7c), body([], get(0), 0x40, 0)] }), { m: { f: down } });
      let deep = 0;
      const again = () => { deep++; e2.f(); };
      const e2 = run(bin({ types: [fn([], [])], imports: [im('m', 'f', 0, 0)], funcs: [0], exports: [ex('f', 0, 1)], code: [body([], call(0))] }), { m: { f: again } });
      return [e.f(0, 1n), most, seen.join(), say(() => e2.f()), deep > 100, e.f(98, 1n)].join(' | ');
    },
    'memory'() {
      const e = run(bin({ types: [fn([I32], [I32]), fn([I32, I32], [])], funcs: [0, 1, 0], mems: [lim(1, 3)], exports: [ex('mem', 2, 0), ex('grow', 0, 0), ex('put', 0, 1), ex('at', 0, 2)], datas: [[0, ...i32c(3), 0x0b, ...str('hello')]],
        code: [body([], get(0), 0x40, 0), body([], get(0), get(1), 0x36, 2, 0), body([], get(0), 0x28, 2, 0)] }));
      const m = e.mem, was = m.buffer, view = new Uint8Array(was);
      const out = [show(m), m === e.mem, was === m.buffer, was.byteLength, bytes(was.slice(2, 9)), m instanceof WebAssembly.Memory];
      e.put(8, 0x01020304); view[12] = 9;
      out.push(bytes(was.slice(8, 14)), e.at(12));
      out.push(m.grow(1), was.byteLength, view.length, m.buffer === was, m.buffer.byteLength, bytes(m.buffer.slice(2, 14)), e.at(65536));
      const second = m.buffer;
      out.push(e.grow(1), second.byteLength, m.buffer.byteLength, e.grow(1), say(() => m.grow(1)), say(() => m.grow(-1)), say(() => m.grow('x')), m.buffer.byteLength, m.grow(0), say(() => m.grow()));
      return out.map(String).join(' | ');
    },
    'memories of their own'() {
      const d = (x) => say(() => new WebAssembly.Memory(x).buffer.byteLength);
      return [d({ initial: 1 }), d({ initial: 0, maximum: 0 }), d({ initial: 2, maximum: 1 }), d({}), d(), d({ initial: -1 }), d({ initial: 65537 }), d({ initial: 1.9 }), d({ initial: '2' }), d({ initial: 1, maximum: 65536 }), d({ initial: 1, maximum: 65537 }),
        say(() => WebAssembly.Memory({ initial: 1 })), say(() => WebAssembly.Memory.prototype.buffer), say(() => new WebAssembly.Memory({ initial: 1 }).buffer.slice(65530).byteLength)].join(' | ');
    },
    'one memory, two modules'() {
      const mem = new WebAssembly.Memory({ initial: 1, maximum: 5 });
      const b = (l) => bin({ types: [fn([I32, I32], []), fn([I32], [I32])], imports: [im('m', 'mem', 2, l)], funcs: [0, 1, 1], exports: [ex('put', 0, 0), ex('at', 0, 1), ex('grow', 0, 2), ex('mem', 2, 0)], code: [body([], get(0), get(1), 0x36, 2, 0), body([], get(0), 0x28, 2, 0), body([], get(0), 0x40, 0)] });
      const a = run(b(lim(1)), { m: { mem } }), c = run(b(lim(1, 5)), { m: { mem } });
      a.put(100, 7);
      const out = [c.at(100), new Int32Array(mem.buffer)[25], a.mem === mem, c.mem === mem, c.grow(2), mem.buffer.byteLength];
      a.put(3 * 65536 - 4, 9);
      out.push(c.at(3 * 65536 - 4), mem.grow(1), a.grow(0));
      for (const l of [lim(4), lim(5), lim(1, 4), lim(1, 9)]) out.push(say(() => typeof run(b(l), { m: { mem } })));
      out.push(say(() => typeof run(b(lim(1, 9)), { m: { mem: new WebAssembly.Memory({ initial: 1 }) } })), say(() => run(b(lim(1)), { m: { mem: {} } })));
      return out.join(' | ');
    },
    'memory in bulk'() {
      const e = run(bin({ types: [fn([I32, I32, I32], []), fn([], [])], funcs: [0, 0, 0, 1], mems: [lim(1)], dataCount: 1, exports: [ex('mem', 2, 0), ex('copy', 0, 0), ex('fill', 0, 1), ex('init', 0, 2), ex('drop', 0, 3)], datas: [[1, ...str('abcdef')]],
        code: [body([], get(0), get(1), get(2), 0xfc, 10, 0, 0), body([], get(0), get(1), get(2), 0xfc, 11, 0), body([], get(0), get(1), get(2), 0xfc, 8, 0, 0), body([], 0xfc, 9, 0)] }));
      const now = () => bytes(e.mem.buffer.slice(0, 12)), out = [];
      e.init(0, 1, 4); out.push(now()); e.copy(2, 0, 6); out.push(now()); e.fill(1, 300, 3); out.push(now());
      out.push(say(() => e.init(0, 3, 4)), say(() => e.fill(65530, 1, 7)), new Uint8Array(e.mem.buffer)[65535], say(() => e.copy(65535, 0, 2)), say(() => e.fill(65536, 0, 0)), say(() => e.fill(65537, 0, 0)));
      e.drop(); out.push(say(() => e.init(0, 0, 1)), say(() => e.init(0, 0, 0)));
      return out.join(' | ');
    },
    'tables of functions'() {
      const e = run(bin({ types: [fn([], [I32]), fn([I32], [I32]), fn([I32], [FUNC]), fn([I32, FUNC], []), fn([FUNC, I32], [I32])], funcs: [0, 0, 1, 2, 3, 4, 0], tables: [[FUNC, ...lim(3, 6)]],
        exports: [ex('t', 1, 0), ex('a', 0, 0), ex('at', 0, 2), ex('get', 0, 3), ex('set', 0, 4), ex('grow', 0, 5), ex('size', 0, 6)], elems: [[0, ...i32c(0), 0x0b, ...vec([0, 1])]],
        code: [body([], i32c(10)), body([], i32c(20)), body([], get(0), 0x11, 0, 0), body([], get(0), 0x25, 0), body([], get(0), get(1), 0x26, 0), body([], get(0), get(1), 0xfc, 15, 0), body([], 0xfc, 16, 0)] }));
      const other = run(one([], [I32], i32c(33))).f;
      const t = e.t, out = [show(t), t === e.t, t.length, t.get(0) === e.a, show(t.get(1)), t.get(1) === t.get(1), show(t.get(2)), say(() => t.get(3)), say(() => t.get(-1)), say(() => t.get('0') === e.a)];
      t.set(2, other); out.push(e.at(2), t.get(2) === other, e.get(2) === other);
      t.set(0, null); out.push(say(() => e.at(0)), show(e.get(0)));
      e.set(0, t.get(1)); out.push(e.at(0), t.get(0) === t.get(1));
      t.set(1); out.push(show(t.get(1)));
      out.push(say(() => t.set(0, () => 1)), say(() => t.set(0, 5)), say(() => t.set(9, null)), say(() => e.set(0, {})), say(() => e.set(7, null)));
      out.push(t.grow(1), t.length, show(t.get(3)), t.grow(1, other), e.at(4), e.grow(other, 1), e.at(5), e.size(), say(() => t.grow(1)), e.grow(null, 1), t.length);
      return out.map(String).join(' | ');
    },
    'tables of values'() {
      const t = new WebAssembly.Table({ element: 'externref', initial: 2, maximum: 40 }, 'first'), o = { o: 1 }, sym = Symbol('s');
      const e = run(bin({ types: [fn([I32], [EXT]), fn([I32, EXT], []), fn([EXT], [I32]), fn([EXT], [EXT]), fn([], [EXT])], imports: [im('m', 't', 1, EXT, lim(1))], funcs: [0, 1, 2, 3, 4], exports: [ex('get', 0, 0), ex('set', 0, 1), ex('none', 0, 2), ex('same', 0, 3), ex('null', 0, 4)],
        code: [body([], get(0), 0x25, 0), body([], get(0), get(1), 0x26, 0), body([], get(0), 0xd1), body([], get(0)), body([], 0xd0, EXT)] }), { m: { t } });
      const out = [t.get(1), e.get(0)];
      e.set(1, o); out.push(t.get(1) === o, e.get(1) === o);
      for (const v of [undefined, null, NaN, -0, 0, '', 5n, true, sym, out, 1.5]) { t.set(0, v); out.push(Object.is(e.get(0), v) && Object.is(e.same(v), v) && Object.is(t.get(0), v), e.none(v)); }
      out.push(show(e.null()), show(e.same()), t.grow(2), show(t.get(3)), t.grow(1, o), t.get(4) === o);
      t.set(3); out.push(show(t.get(3)));
      const many = Array.from({ length: 30 }, (_, i) => ({ i }));
      t.grow(30); many.forEach((x, i) => t.set(5 + i, x));
      for (let i = 0; i < 30000; i++) e.same({ i });
      out.push(many.every((x, i) => e.get(5 + i) === x), e.get(1) === o);
      return out.map(String).join(' | ');
    },
    'tables: what is asked for'() {
      const d = (...x) => say(() => { const t = new WebAssembly.Table(...x); return [t.length, t.length ? show(t.get(0)) : '']; });
      return [d({ element: 'anyfunc', initial: 1 }), d({ element: 'externref', initial: 1 }), d({ element: 'i32', initial: 1 }), d({ initial: 1 }), d({ element: 'anyfunc' }), d({ element: 'anyfunc', initial: 3, maximum: 2 }), d(5), d({ element: 'externref', initial: 1 }, null), d({ element: 'anyfunc', initial: 1 }, {})].join(' | ');
    },
    'table instructions'() {
      const e = run(bin({ types: [fn([], [I32]), fn([I32], [I32]), fn([I32, I32, I32], []), fn([], [])], funcs: [0, 0, 1, 2, 2, 3], tables: [[FUNC, ...lim(6)], [FUNC, ...lim(4)]], exports: [ex('t', 1, 0), ex('u', 1, 1), ex('at', 0, 2), ex('init', 0, 3), ex('copy', 0, 4), ex('drop', 0, 5)],
        elems: [[1, 0, ...vec([1, 0, 1])], [3, 0, ...vec([0])]],
        code: [body([], i32c(1)), body([], i32c(2)), body([], get(0), 0x11, 0, 1), body([], get(0), get(1), get(2), 0xfc, 12, 0, 0), body([], get(0), get(1), get(2), 0xfc, 14, 1, 0), body([], 0xfc, 13, 0)] }));
      const now = (t) => Array.from({ length: t.length }, (_, i) => (t.get(i) ? t.get(i)() : '-')).join('');
      e.init(1, 0, 3); const out = [now(e.t)]; e.copy(0, 1, 4); out.push(now(e.u), e.at(0), say(() => e.at(3)));
      out.push(say(() => e.init(0, 2, 2)), say(() => e.copy(1, 0, 4)), now(e.u)); e.drop(); out.push(say(() => e.init(0, 0, 1)), say(() => e.init(0, 0, 0)));
      return out.join(' | ');
    },
    'globals'() {
      const G = WebAssembly.Global, n = new G({ value: 'i64', mutable: true }, 5n), k = new G({ value: 'f32' }, 0.1), o = {}, x = new G({ value: 'externref', mutable: true }, o);
      const b = bin({ types: [fn([I64], [I64]), fn([], [EXT])], imports: [im('m', 'n', 3, I64, 1), im('m', 'k', 3, F32, 0), im('m', 'x', 3, EXT, 1)], funcs: [0, 1], globals: [[I32, 1, ...i32c(-7), 0x0b], [F32, 0, 0x23, 1, 0x0b], [FUNC, 0, 0xd2, 0, 0x0b], [I64, 0, ...i64c(-(2n ** 63n)), 0x0b]],
        exports: [ex('n', 3, 0), ex('i', 3, 3), ex('k2', 3, 4), ex('fn', 3, 5), ex('least', 3, 6), ex('add', 0, 0), ex('x', 0, 1)], code: [body([], 0x23, 0, get(0), 0x7c, 0x24, 0, 0x23, 0), body([], 0x23, 2)] });
      const a = run(b, { m: { n, k, x } }), c = run(b, { m: { n, k, x } });
      const out = [show(n), a.n === n, a.add(2n), c.add(2n), n.value, say(() => { n.value = 100n; return a.add(0n); }), say(() => { n.value = 1; }), a.i.value, say(() => { a.i.value = 2.7; return [a.i.value, c.i.value]; }), a.k2.value === k.value, k.value, say(() => { k.value = 1; }),
        a.fn.value === a.add, a.least.value, a.x() === o];
      const still = new G({ value: 'externref' }, o), one = new G({ value: 'anyfunc' }, a.add);
      const e = run(bin({ types: [fn([], [EXT])], imports: [im('m', 'still', 3, EXT, 0), im('m', 'one', 3, FUNC, 0)], funcs: [0], globals: [[EXT, 0, 0x23, 0, 0x0b], [FUNC, 0, 0x23, 1, 0x0b], [EXT, 0, 0xd0, EXT, 0x0b]], exports: [ex('still', 3, 0), ex('one', 3, 1), ex('s2', 3, 2), ex('o2', 3, 3), ex('no', 3, 4), ex('f', 0, 0)], code: [body([], 0x23, 2)] }), { m: { still, one } });
      out.push(still.value === o, one.value === a.add, e.still === still, e.f() === o, e.s2.value === o, e.o2.value === a.add, e.no.value, say(() => { still.value = 1; }), say(() => { e.s2.value = 1; }));
      const plain = run(bin({ imports: [im('m', 'v', 3, EXT, 0), im('m', 'w', 3, FUNC, 0)], exports: [ex('v', 3, 0), ex('w', 3, 1)] }), { m: { v: o, w: a.add } });
      out.push(plain.v.value === o, plain.w.value === a.add, say(() => run(bin({ imports: [im('m', 'v', 3, EXT, 1)] }), { m: { v: o } })), say(() => run(bin({ imports: [im('m', 'v', 3, EXT, 1)] }), { m: { v: still } })), say(() => run(bin({ imports: [im('m', 'v', 3, FUNC, 0)] }), { m: { v: () => 1 } })));
      x.value = 'other'; out.push(c.x(), n + 1n, show(new G({ value: 'i32' }).value), show(new G({ value: 'i64' }).value), show(new G({ value: 'externref' }).value), show(new G({ value: 'externref' }, null).value), show(new G({ value: 'anyfunc' }).value), say(() => new G({ value: 'x' })), say(() => new G()), say(() => new G({ value: 'i64' }, 1)));
      const v = run(b, { m: { n, k: 2.5, x } }); out.push(v.k2.value, say(() => run(b, { m: { n: 5n, k, x } })), say(() => run(b, { m: { n, k: 5n, x } })), say(() => run(b, { m: { n: k, k, x } })), say(() => run(b, { m: { n, k: n, x } })));
      return out.map(String).join(' | ');
    },
    'what an import must be'() {
      const f = one([I32], [I32], get(0)), wants = (t) => bin({ types: [fn(...t)], imports: [im('a', 'b', 0, 0)], exports: [ex('b', 0, 0)] });
      const real = run(f).f, js = (x) => x + 1, w = wants([[I32], [I32]]);
      const out = [say(() => run(w)), say(() => run(w, 5)), say(() => run(w, {})), say(() => run(w, { a: 5 })), say(() => run(w, { a: {} })), say(() => run(w, { a: { b: {} } })), say(() => run(wants([[I64], [I32]]), { a: { b: real } })), say(() => run(f, null)), say(() => run(f, undefined).f(3)), say(() => run(f, 5))];
      const a = run(w, { a: { b: real } }).b, b = run(w, { a: { b: js } }).b;
      out.push(a === real, b === js, show(b), b(1), run(w, { a: { b } }).b === b, say(() => run(w, { a: { get b() { throw new EvalError(); } } })));
      const t = (l) => bin({ imports: [im('a', 't', 1, FUNC, l)] });
      const T = new WebAssembly.Table({ element: 'anyfunc', initial: 2, maximum: 4 });
      out.push(say(() => typeof run(t(lim(2, 4)), { a: { t: T } })), say(() => run(t(lim(3)), { a: { t: T } })), say(() => run(t(lim(1, 3)), { a: { t: T } })), say(() => run(t(lim(1)), { a: { t: new WebAssembly.Table({ element: 'externref', initial: 2 }) } })), say(() => run(t(lim(1)), { a: { t: [] } })));
      return out.map(String).join(' | ');
    },
    'when it begins'() {
      const seen = [];
      const b = (at, code) => bin({ types: [fn([], []), fn([I32], [])], imports: [im('m', 'see', 0, 1), im('m', 'mem', 2, lim(1)), im('m', 't', 1, FUNC, lim(2))], funcs: [0], start: 1, elems: [[0, ...i32c(1), 0x0b, ...vec([1])]], datas: [[0, ...i32c(0), 0x0b, 65], [0, ...i32c(at), 0x0b, ...str('z')]].map((d) => (d.at(-1) === 65 ? [...d.slice(0, -1), ...str('A')] : d)),
        code: [body([], i32c(0), 0x2d, 0, 0, call(0), code)] });
      const m = () => ({ see: (x) => seen.push(x), mem: new WebAssembly.Memory({ initial: 1 }), t: new WebAssembly.Table({ element: 'anyfunc', initial: 2 }) });
      const ok = m(), late = m(), stops = m();
      const out = [say(() => run(b(5, []), { m: ok })), say(() => run(b(65536, []), { m: late })), new Uint8Array(late.mem.buffer)[0], say(() => run(b(5, 0), { m: stops })), typeof stops.t.get(1)];
      return [...out, seen.join()].join(' | ');
    },
    'about a module'() {
      const M = WebAssembly.Module;
      const m = new M(bin({ types: [fn([I32], [])], imports: [im('a', 'f', 0, 0), im('', 'g', 3, I32, 0), im('a', 'mem', 2, lim(1)), im('a', 't', 1, EXT, lim(1))], exports: [ex('f', 0, 0), ex('mem', 2, 0), ex('t', 1, 0), ex('g', 3, 0)], custom: [['x', [1, 2]], ['y', []], ['x', [3]]] }));
      const c = M.customSections(m, 'x');
      return [JSON.stringify(M.imports(m)), JSON.stringify(M.exports(m)), c.map(bytes).join('/'), c[0] instanceof ArrayBuffer, M.customSections(m, 'no').length, say(() => M.customSections(m)), say(() => M.exports({})), say(() => M(bin({}))), show(m), String(WebAssembly), say(() => new WebAssembly.Instance({}))].join(' | ');
    },
    async 'good and bad modules'() {
      const good = one([I32], [I32], get(0)), W = WebAssembly, out = [];
      const wrong = { empty: new Uint8Array(), text: new TextEncoder().encode('<!doctype html>'), version: good.slice().fill(2, 4, 5), short: good.slice(0, -3), types: one([I32], [I64], get(0)), local: one([], [I32], get(3)), left: one([], [], i32c(1)), noend: good.slice().fill(1, good.length - 1), twice: bin({ types: [fn([], [])], funcs: [0, 0], exports: [ex('a', 0, 0), ex('a', 0, 1)], code: [body([]), body([])] }), mem: bin({ mems: [lim(70000)] }), start: bin({ start: 3 }) };
      for (const [k, b] of Object.entries(wrong)) out.push(`${k} ${W.validate(b)} ${say(() => new W.Module(b))}`);
      const later = async (f) => { try { return show(await f()); } catch (e) { return '! ' + e.name; } };
      out.push(W.validate(good), W.validate(good.buffer), say(() => W.validate('x')), say(() => new W.Module()), say(() => new W.Module([1])));
      const both = await W.instantiate(good), m = await W.compile(good), i = await W.instantiate(m);
      out.push(Object.keys(both).join(), both.instance.exports.f(4), show(m), show(i), i instanceof W.Instance, i.exports.f(5));
      out.push(await later(() => W.instantiate(wrong.text)), await later(() => W.compile()), await later(() => W.instantiate(good, 5)), await later(() => W.instantiate(m, 5)), await later(() => W.compileStreaming(5)));
      const part = new Uint8Array(good.length + 9).fill(255); part.set(good, 5); out.push(new W.Instance(new W.Module(part.subarray(5, 5 + good.length))).exports.f(6));
      for (const E of ['CompileError', 'LinkError', 'RuntimeError']) { const e = new W[E]('m', { cause: 1 }); out.push([e instanceof Error, e instanceof W[E], e.name, e.message, e.cause, String(e)].join()); }
      return out.map(String).join(' | ');
    },
  };
  const all = async () => {
    const out = {};
    for (const [k, f] of Object.entries(cases)) { try { out[k] = await f(); } catch (e) { out[k] = `! ${e?.name}: ${e?.message} ${e?.stack}`; } }
    return out;
  };
  if (typeof process !== 'undefined') all().then((o) => console.log(JSON.stringify(o, null, 1)));
  return all;
})();
