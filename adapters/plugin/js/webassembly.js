// WebAssembly for a plugin, as a browser has it (WebAssembly JavaScript
// Interface). The modules run in the engine (../wasm.go), next to QuickJS;
// this file is the objects a plugin sees, and turns values into what goes
// through the slots: 8 bytes each, the first one saying from where on they
// are free.
(native, room) => {
  'use strict';
  const g = globalThis;
  const { Response } = g;
  // The things native does. ../wasm.go has the same list.
  const [COMPILE, CUSTOM, INSTANTIATE, CALL, WHY, SIG, MEMORY, BUFFER, MEMORY_GROW, TABLE, TABLE_GET, TABLE_SET, TABLE_GROW,
    TABLE_SIZE, GLOBAL, GLOBAL_GET, GLOBAL_SET, LIVE] = Array(18).keys();
  const I32 = 0x7f, I64 = 0x7e, F32 = 0x7d, F64 = 0x7c, V128 = 0x7b, FUNC = 0x70, EXTERN = 0x6f;
  const types = { __proto__: null, i32: I32, i64: I64, f32: F32, f64: F64, v128: V128, externref: EXTERN, anyfunc: FUNC, funcref: FUNC };
  const i32 = new Int32Array(room), u32 = new Uint32Array(room), i64 = new BigInt64Array(room), f32 = new Float32Array(room), f64 = new Float64Array(room);
  const SLOTS = f64.length;
  let top = u32[0] = 1;

  const subclass = (name, code) => {
    const E = { [name]: class extends Error { constructor(...a) { super(...a); } } }[name];
    Object.defineProperty(E.prototype, 'name', { value: name, writable: true, configurable: true });
    return E;
  };
  const CompileError = subclass('CompileError'), LinkError = subclass('LinkError'), RuntimeError = subclass('RuntimeError');
  const errors = { __proto__: null, CompileError, LinkError, RuntimeError, RangeError, TypeError };
  // do asks native, and throws what went wrong.
  const ask = (...a) => {
    const r = native(...a);
    if (r === -1) { const [type, words] = native(WHY); throw new (errors[type] ?? RuntimeError)(words); }
    return r;
  };
  // hold takes n free slots; its answer is the first. top = that gives them back.
  const hold = (n) => {
    const base = top;
    if (base + n > SLOTS) throw new RangeError('Maximum call stack size exceeded');
    u32[0] = top = base + n;
    return base;
  };
  const release = (base) => { u32[0] = top = base; };

  // --- JavaScript's values in a module (externref): by number, 0 is null ------------------------------

  let values = [null], numbers = new Map(), free = [], most = 10000;
  const refer = (v) => {
    if (v === null) return 0;
    const minus = v === 0 && 1 / v < 0; // a Map takes -0 for 0
    let n = minus ? undefined : numbers.get(v);
    if (n === undefined) {
      n = free.length ? free.pop() : values.length;
      values[n] = v;
      if (!minus) numbers.set(v, n);
    }
    return n;
  };
  // Forget the ones no module holds any more. Only while none runs.
  const tidy = () => {
    const live = new Uint8Array(values.length);
    for (const n of new Uint32Array(ask(LIVE))) live[n] = 1;
    free = [];
    for (let n = 1; n < values.length; n++) {
      if (live[n]) continue;
      if (values[n] !== undefined || numbers.get(undefined) === n) numbers.delete(values[n]);
      values[n] = undefined;
      free.push(n);
    }
    most = Math.max(10000, 2 * (values.length - free.length));
  };

  // --- Values to and from slots -----------------------------------------------------------------------

  const put = (type, v, at) => {
    switch (type) {
      case I32: i32[2 * at] = v; break;
      case I64: i64[at] = v; break;
      case F32: f32[2 * at] = v; break;
      case F64: f64[at] = v; break;
      case EXTERN: u32[2 * at] = refer(v); break;
      case FUNC: {
        const id = v === null ? -1 : typeof v === 'function' ? ids.get(v) : undefined;
        if (id === undefined) throw new TypeError('a function reference is null or a function a module exports');
        u32[2 * at] = id + 1;
        break;
      }
      default: throw new TypeError('a v128 can\'t pass between JavaScript and WebAssembly');
    }
  };
  const get = (type, at) => {
    switch (type) {
      case I32: return i32[2 * at];
      case I64: return i64[at];
      case F32: return f32[2 * at];
      case F64: return f64[at];
      case EXTERN: return values[u32[2 * at]];
      case FUNC: { const id = u32[2 * at]; return id ? functionOf(id - 1) : null; }
      default: throw new TypeError('a v128 can\'t pass between JavaScript and WebAssembly');
    }
  };
  const initial = (type) => (type === EXTERN ? undefined : type === FUNC ? null : type === I64 ? 0n : 0);

  // --- Functions --------------------------------------------------------------------------------------

  const functions = [], ids = new WeakMap(), sigs = [];
  let running = 0;
  const functionOf = (id) => {
    if (functions[id]) return functions[id];
    const [params, results, name] = ask(SIG, id);
    const np = params.length, nr = results.length, n = np > nr ? np : nr;
    const f = {
      [name](...a) {
        if (running === 0 && values.length - free.length > most) tidy();
        const base = hold(n);
        running++;
        try {
          for (let i = 0; i < np; i++) put(params[i], a[i], base + i);
          if (native(CALL, id, base) === -1) { const [type, words] = native(WHY); throw new (errors[type] ?? RuntimeError)(words); }
          if (nr === 0) return undefined;
          if (nr === 1) return get(results[0], base);
          return results.map((t, i) => get(t, base + i));
        } finally {
          running--;
          release(base);
        }
      },
    }[name];
    Object.defineProperty(f, 'length', { value: np, configurable: true });
    ids.set(f, id);
    functions[id] = f;
    sigs[id] = [params, results];
    return f;
  };

  // The functions of JavaScript's that modules were given.
  const given = [];
  const enter = (n, base) => {
    const [f, params, results] = given[n];
    const was = top;
    u32[0] = top = base + (params.length > results.length ? params.length : results.length);
    try {
      const a = [];
      for (let i = 0; i < params.length; i++) a[i] = get(params[i], base + i);
      const r = f(...a);
      if (results.length === 1) put(results[0], r, base);
      else if (results.length > 1) {
        const all = [...r];
        if (all.length !== results.length) throw new TypeError(`${all.length} results, not ${results.length}`);
        for (let i = 0; i < all.length; i++) put(results[i], all[i], base + i);
      }
      return 0;
    } finally {
      release(was);
    }
  };

  // --- What its classes share ---------------------------------------------------------------------------

  const inner = new WeakMap();
  const self = (o, C) => {
    const x = o !== null && typeof o === 'object' ? inner.get(o) : undefined;
    if (!x || x.C !== C) throw new TypeError(`this isn't a WebAssembly.${C.name}`);
    return x;
  };
  const is = (o, C) => o !== null && typeof o === 'object' && inner.get(o)?.C === C;
  // An object for something a module exports: always the same one.
  const seen = { __proto__: null, Memory: [], Table: [], Global: [] };
  const wrap = (C, id, more) => {
    const list = seen[C.name];
    if (!list[id]) { const o = Object.create(C.prototype); inner.set(o, { C, id, ...more }); list[id] = o; }
    return list[id];
  };
  const object = (o, what) => { if (o === null || typeof o !== 'object' && typeof o !== 'function') throw new TypeError(`${what} is an object`); return o; };
  const whole = (v, what) => {
    const n = Math.trunc(Number(v));
    if (!(n >= 0 && n <= 0xffffffff)) throw new TypeError(`${what} is a whole number from 0 to 4294967295`);
    return n;
  };
  // { initial, maximum } of a memory or a table.
  const limits = (d, most) => {
    const min = d.initial ?? d.minimum;
    if (min === undefined) throw new TypeError('it needs an initial size');
    const from = whole(min, 'initial'), to = d.maximum === undefined ? -1 : whole(d.maximum, 'maximum');
    if (to >= 0 && to < from) throw new RangeError('its maximum is less than its initial size');
    if (from > most || (to > most && most === 65536)) throw new RangeError('it is too large');
    return [from, to];
  };
  const bytesOf = (b) => {
    if (b instanceof ArrayBuffer) return [b, 0, b.byteLength];
    if (ArrayBuffer.isView(b)) return [b.buffer, b.byteOffset, b.byteLength];
    throw new TypeError('a WebAssembly module is an ArrayBuffer or a typed array');
  };

  // --- Module and Instance ------------------------------------------------------------------------------

  const compiled = (bytes) => ask(COMPILE, ...bytesOf(bytes));
  class Module {
    constructor(bytes) { inner.set(this, { C: Module, ...compiled(bytes) }); }
    static exports(m) { return self(m, Module).exports.map(([name, kind]) => ({ name, kind })); }
    static imports(m) { return self(m, Module).imports.map(([module, name, kind]) => ({ module, name, kind })); }
    static customSections(m, name) {
      const { id, customs } = self(m, Module);
      if (name === undefined) throw new TypeError('customSections needs a name');
      const want = String(name), out = [];
      customs.forEach((c, i) => { if (c === want) out.push(ask(CUSTOM, id, i)); });
      return out;
    }
  }

  const exportsOf = (m, from) => {
    const { id, imports } = self(m, Module);
    if (from !== undefined) object(from, 'the imports');
    else if (imports.length) throw new TypeError('the module needs imports');
    const base = hold(imports.length + 1);
    try {
      const list = imports.map(([module, name, kind, type, mutable, params, results]) => {
        const v = object(from[module], `the imports' "${module}"`)[name];
        const no = (what) => new LinkError(`WebAssembly: the import ${module}.${name} isn't ${what}`);
        switch (kind) {
          case 'function': {
            if (typeof v !== 'function') throw no('a function');
            const f = ids.get(v);
            return f === undefined ? [given.push([v, params, results]) - 1, 0] : [f, 1];
          }
          case 'memory': if (!is(v, Memory)) throw no('a WebAssembly.Memory'); return [inner.get(v).id, 0];
          case 'table': if (!is(v, Table)) throw no('a WebAssembly.Table'); return [inner.get(v).id, 0];
          default: {
            if (is(v, Global)) return [inner.get(v).id, 0];
            const fits = type === I64 ? typeof v === 'bigint' : type === EXTERN || (type !== FUNC && typeof v === 'number') || (type === FUNC && (v === null || ids.has(v)));
            if (mutable || !fits || type === V128) throw no('a WebAssembly.Global, or a value of its type');
            return [make(type, 0, v), 0];
          }
        }
      });
      list.forEach(([n, exported], i) => { u32[2 * (base + i)] = n; u32[2 * (base + i) + 1] = exported; });
      const out = Object.create(null);
      for (const [name, kind, n, type, mutable] of ask(INSTANTIATE, id, base)) {
        out[name] = kind === 'function' ? functionOf(n) : kind === 'memory' ? wrap(Memory, n) : kind === 'table' ? wrap(Table, n, { type }) : wrap(Global, n, { type, mutable });
      }
      return Object.freeze(out);
    } finally {
      release(base);
    }
  };
  class Instance {
    constructor(module, imports) { instance(this, module, imports); }
    get exports() { return self(this, Instance).exports; }
  }
  const instance = (o, module, imports) => { inner.set(o, { C: Instance, exports: exportsOf(module, imports) }); return o; };

  // --- Memory, Table, Global ------------------------------------------------------------------------------

  // A memory's ArrayBuffer is the memory itself: nothing may take it over.
  const lent = new WeakSet(), { apply } = Reflect, { has, add } = WeakSet.prototype;
  class Memory {
    constructor(d) {
      object(d, 'a memory\'s description');
      if (d.shared) throw new TypeError('a shared memory isn\'t supported');
      const id = ask(MEMORY, ...limits(d, 65536));
      inner.set(this, { C: Memory, id });
      seen.Memory[id] = this;
    }
    get buffer() {
      const m = self(this, Memory);
      if (!m.buffer || m.buffer.byteLength === 0) apply(add, lent, [m.buffer = ask(BUFFER, m.id)]);
      return m.buffer;
    }
    grow(n) { const { id } = self(this, Memory); return ask(MEMORY_GROW, id, whole(n, 'delta')); }
  }
  for (const name of ['transfer', 'transferToFixedLength', 'transferToImmutable']) {
    const was = ArrayBuffer.prototype[name];
    if (was) {
      Object.defineProperty(ArrayBuffer.prototype, name, {
        value: { [name](...a) { if (typeof this === 'object' && this && apply(has, lent, [this])) throw new TypeError('a WebAssembly memory can\'t be transferred'); return apply(was, this, a); } }[name],
        writable: true, configurable: true,
      });
    }
  }

  const slot = (f) => { const base = hold(1); try { return f(base); } finally { release(base); } };
  class Table {
    constructor(d, ...init) {
      object(d, 'a table\'s description');
      const type = types[String(d.element)];
      if (type !== FUNC && type !== EXTERN) throw new TypeError('a table\'s element is "anyfunc" or "externref"');
      const [min, max] = limits(d, 0xffffffff);
      const id = slot((at) => { put(type, init[0] === undefined ? initial(type) : init[0], at); return ask(TABLE, type, min, max, at); });
      inner.set(this, { C: Table, id, type });
      seen.Table[id] = this;
    }
    get length() { return ask(TABLE_SIZE, self(this, Table).id) >>> 0; }
    get(i) {
      const { id, type } = self(this, Table), n = whole(i, 'index');
      return slot((at) => { ask(TABLE_GET, id, n, at); return get(type, at); });
    }
    set(i, ...v) {
      const { id, type } = self(this, Table), n = whole(i, 'index');
      slot((at) => { put(type, v.length ? v[0] : initial(type), at); ask(TABLE_SET, id, n, at); });
    }
    grow(by, ...v) {
      const { id, type } = self(this, Table), n = whole(by, 'delta');
      return slot((at) => { put(type, v.length ? v[0] : initial(type), at); return ask(TABLE_GROW, id, n, at); });
    }
  }

  const make = (type, mutable, v) => slot((at) => { i64[at] = 0n; put(type, v, at); return ask(GLOBAL, type, mutable, at); });
  class Global {
    constructor(d, v) {
      object(d, 'a global\'s description');
      const mutable = d.mutable ? 1 : 0, type = types[String(d.value)];
      if (type === undefined) throw new TypeError(`"${d.value}" isn't a type of value`);
      const id = make(type, mutable, v === undefined ? initial(type) : v);
      inner.set(this, { C: Global, id, type, mutable });
      seen.Global[id] = this;
    }
    get value() { const { id, type } = self(this, Global); return slot((at) => { ask(GLOBAL_GET, id, at); return get(type, at); }); }
    set value(v) {
      const { id, type, mutable } = self(this, Global);
      if (!mutable) throw new TypeError('this WebAssembly.Global never changes');
      slot((at) => { put(type, v, at); ask(GLOBAL_SET, id, at); });
    }
    valueOf() { return this.value; }
  }

  // --- The functions ------------------------------------------------------------------------------------

  const streamed = async (source) => {
    const r = await source;
    if (!(r instanceof Response)) throw new TypeError('WebAssembly: a Response, or a promise of one');
    if (!r.ok) throw new TypeError(`WebAssembly: the answer was ${r.status}`);
    const type = r.headers.get('content-type') ?? '';
    if (type.trim().toLowerCase() !== 'application/wasm') throw new TypeError(`WebAssembly: its type is "${type}", not application/wasm`);
    return new Module(await r.arrayBuffer());
  };
  const both = (module, imports) => ({ module, instance: new Instance(module, imports) });
  const WebAssembly = {
    validate(bytes) {
      const b = bytesOf(bytes);
      if (native(COMPILE, ...b) !== -1) return true;
      return false;
    },
    async compile(bytes) { return new Module(bytes); },
    async instantiate(source, imports) { return is(source, Module) ? new Instance(source, imports) : both(new Module(source), imports); },
    compileStreaming: (source) => streamed(source),
    async instantiateStreaming(source, imports) { return both(await streamed(source), imports); },
    Module, Instance, Memory, Table, Global, CompileError, LinkError, RuntimeError,
  };
  for (const k of Object.keys(WebAssembly)) Object.defineProperty(WebAssembly, k, { enumerable: false });
  Object.defineProperty(WebAssembly, Symbol.toStringTag, { value: 'WebAssembly', configurable: true });
  for (const C of [Module, Instance, Memory, Table, Global]) Object.defineProperty(C.prototype, Symbol.toStringTag, { value: `WebAssembly.${C.name}`, configurable: true });
  Object.defineProperty(g, 'WebAssembly', { value: WebAssembly, writable: true, configurable: true });
  return enter;
}
