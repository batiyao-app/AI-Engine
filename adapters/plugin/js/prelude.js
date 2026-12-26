// What a plugin finds in its sandbox (https://developer.batiyao.com/ai-plugins).
// QuickJS gives the language; this file adds the web's names (fetch, URL,
// WebSocket, crypto, timers) and batiyao.plugin. It decides nothing: every
// request goes as a message to the engine (Go), which checks it. Code in the
// sandbox can change anything here and gains nothing by it.
(() => {
  'use strict';
  const g = globalThis;
  const { stringify, parse } = JSON;
  const { in: sin, out: sout } = g.__std;
  delete g.__std;

  // --- Messages -------------------------------------------------------------

  let out = [], at = 0, current;
  const waiting = new Map();
  let ids = 0;

  const post = (m, buf) => { out[out.length] = [stringify(m), buf]; };

  // take gives the next message ("" when there is none), takeBuf the bytes
  // that go with it.
  const take = () => {
    if (at === out.length) { out = []; at = 0; current = undefined; return ''; }
    const m = out[at];
    out[at++] = undefined;
    current = m[1];
    return m[0];
  };
  const takeBuf = () => { const b = current; current = undefined; return b; };

  // ask sends a request and resolves with the engine's answer.
  const ask = (m, buf) => new Promise((resolve, reject) => {
    m.id = ++ids;
    waiting.set(m.id, [resolve, reject]);
    post(m, buf);
  });

  const dispatch = (m, buf) => {
    switch (m.t) {
      case 'done': {
        const w = waiting.get(m.id);
        if (!w) return;
        waiting.delete(m.id);
        if (m.error !== undefined) {
          const E = m.name === 'TypeError' ? TypeError : m.name === 'RangeError' ? RangeError : null;
          w[1](E ? new E(m.error) : m.name ? new DOMException(m.error, m.name) : new Error(m.error));
        } else {
          w[0]({ v: m.v, buf });
        }
        return;
      }
      case 'timer': return fire(m.id);
      case 'ws': return sockets.get(m.id)?.[tell](m, buf);
      case 'rpc': return run(m.id, m.m);
      case 'init': return begin(m);
    }
  };

  // --- What can't wait: random bytes and UTF-8 -------------------------------

  const word = new ArrayBuffer(4);
  const answerLength = () => {
    sin.read(word, 0, 4);
    return new DataView(word).getUint32(0, true);
  };
  const random = (n) => {
    sout.puts('r' + n);
    sout.flush();
    const b = new ArrayBuffer(answerLength());
    if (b.byteLength) sin.read(b, 0, b.byteLength);
    return b;
  };
  const encode = (s) => {
    if (s === '') return new Uint8Array(0);
    sout.puts('e' + s);
    sout.flush();
    const b = new ArrayBuffer(answerLength());
    if (b.byteLength) sin.read(b, 0, b.byteLength);
    return new Uint8Array(b);
  };
  const decode = (b, fatal) => {
    if (!b.byteLength) return '';
    sout.puts(fatal ? 'D' : 'd');
    sout.write(b.buffer, b.byteOffset, b.byteLength);
    sout.flush();
    const n = answerLength();
    if (n === 0xffffffff) throw new TypeError('The encoded data was not valid utf-8');
    return n ? sin.readAsString(n) : '';
  };
  const urlParts = (ref, base) => {
    sout.puts('u' + stringify(base === undefined ? [ref] : [ref, base]));
    sout.flush();
    const n = answerLength();
    return n ? parse(sin.readAsString(n)) : null;
  };

  // --- Small helpers ----------------------------------------------------------

  const isBuffer = (x) => x instanceof ArrayBuffer || ArrayBuffer.isView(x);
  const view = (x) => ArrayBuffer.isView(x) ? new Uint8Array(x.buffer, x.byteOffset, x.byteLength) : new Uint8Array(x);
  // exact is x's bytes as an ArrayBuffer of its own.
  const exact = (x) => { const v = view(x); const b = new Uint8Array(v.byteLength); b.set(v); return b.buffer; };
  const join = (parts) => {
    let n = 0;
    for (const p of parts) n += p.byteLength;
    const all = new Uint8Array(n);
    n = 0;
    for (const p of parts) { all.set(p, n); n += p.byteLength; }
    return all;
  };
  const define = (o) => {
    for (const k of Object.keys(o)) {
      Object.defineProperty(g, k, { value: o[k], writable: true, configurable: true, enumerable: false });
    }
  };
  const aborted = () => new DOMException('The operation was aborted.', 'AbortError');

  // --- TextEncoder, TextDecoder ------------------------------------------------

  class TextEncoder {
    get encoding() { return 'utf-8'; }
    encode(s = '') { return encode(String(s)); }
    encodeInto(s, to) {
      s = String(s);
      let read = 0, written = 0;
      for (const c of s) {
        const b = encode(c);
        if (written + b.length > to.length) break;
        to.set(b, written);
        written += b.length;
        read += c.length;
      }
      return { read, written };
    }
  }
  const encodings = {
    'utf-8': 'utf-8', utf8: 'utf-8', 'unicode-1-1-utf-8': 'utf-8',
    'utf-16le': 'utf-16le', 'utf-16': 'utf-16le', ucs2: 'utf-16le',
    latin1: 'windows-1252', 'iso-8859-1': 'windows-1252', ascii: 'windows-1252', 'us-ascii': 'windows-1252', 'windows-1252': 'windows-1252',
  };
  const chars = (codes) => {
    let s = '';
    for (let i = 0; i < codes.length; i += 8192) s += String.fromCharCode.apply(null, codes.subarray(i, i + 8192));
    return s;
  };
  const high1252 = '\u20ac\u0081\u201a\u0192\u201e\u2026\u2020\u2021\u02c6\u2030\u0160\u2039\u0152\u008d\u017d\u008f\u0090\u2018\u2019\u201c\u201d\u2022\u2013\u2014\u02dc\u2122\u0161\u203a\u0153\u009d\u017e\u0178';
  // cut is how many bytes at the end of b begin a character that isn't whole.
  const cut = (b) => {
    for (let i = 1; i <= 3 && i <= b.length; i++) {
      const c = b[b.length - i];
      if (c < 0x80) return 0;
      if (c >= 0xc0) return (c >= 0xf0 ? 4 : c >= 0xe0 ? 3 : 2) > i ? i : 0;
    }
    return 0;
  };
  class TextDecoder {
    #enc; #fatal; #keepBOM; #rest = null; #begun = false;
    constructor(label = 'utf-8', { fatal = false, ignoreBOM = false } = {}) {
      this.#enc = encodings[String(label).trim().toLowerCase()];
      if (!this.#enc) throw new RangeError(`The encoding label provided ('${label}') is not supported here`);
      this.#fatal = !!fatal;
      this.#keepBOM = !!ignoreBOM;
    }
    get encoding() { return this.#enc; }
    get fatal() { return this.#fatal; }
    get ignoreBOM() { return this.#keepBOM; }
    decode(input, { stream = false } = {}) {
      let b = input === undefined ? new Uint8Array(0) : view(input);
      if (this.#rest) { b = join([this.#rest, b]); this.#rest = null; }
      if (stream) {
        const n = this.#enc === 'utf-8' ? cut(b) : this.#enc === 'utf-16le' ? b.length % 2 : 0;
        if (n) { this.#rest = b.slice(b.length - n); b = b.subarray(0, b.length - n); }
      }
      let s;
      if (this.#enc === 'utf-8') s = decode(b, this.#fatal);
      else if (this.#enc === 'utf-16le') s = chars(new Uint16Array(exact(b.subarray(0, b.length & ~1)))) + (b.length % 2 ? '\ufffd' : '');
      else s = chars(b).replace(/[\x80-\x9f]/g, (c) => high1252[c.charCodeAt(0) - 128]);
      if (!this.#begun && s !== '') {
        this.#begun = true;
        if (!this.#keepBOM && s.charCodeAt(0) === 0xfeff) s = s.slice(1);
      }
      if (!stream) this.#begun = false;
      return s;
    }
  }

  // --- Events -------------------------------------------------------------------

  class Event {
    constructor(type, init = {}) {
      this.type = String(type);
      this.bubbles = false;
      this.cancelable = !!init.cancelable;
      this.defaultPrevented = false;
      this.target = this.currentTarget = null;
      this.timeStamp = performance.now();
    }
    preventDefault() { if (this.cancelable) this.defaultPrevented = true; }
    stopPropagation() {}
    stopImmediatePropagation() { this.stopped = true; }
  }
  class MessageEvent extends Event {
    constructor(type, init = {}) { super(type, init); this.data = init.data ?? null; this.origin = init.origin ?? ''; }
  }
  class CloseEvent extends Event {
    constructor(type, init = {}) {
      super(type, init);
      this.code = init.code ?? 0;
      this.reason = init.reason ?? '';
      this.wasClean = !!init.wasClean;
      if (init.status !== undefined) this.status = init.status;
    }
  }
  class ErrorEvent extends Event {
    constructor(type, init = {}) { super(type, init); this.message = init.message ?? ''; this.error = init.error; }
  }
  const problem = (e) => post({ t: 'log', level: 'error', text: words([e]) });
  class EventTarget {
    #on = new Map();
    addEventListener(type, f, o) {
      if (!f) return;
      const l = this.#on.get(type) ?? [];
      if (l.some((x) => x.f === f)) return;
      l.push({ f, once: typeof o === 'object' && !!o?.once });
      this.#on.set(type, l);
    }
    removeEventListener(type, f) {
      const l = this.#on.get(type);
      if (l) this.#on.set(type, l.filter((x) => x.f !== f));
    }
    dispatchEvent(e) {
      e.target = e.currentTarget = this;
      const call = (f) => {
        try { typeof f === 'function' ? f.call(this, e) : f.handleEvent(e); } catch (x) { problem(x); }
      };
      const own = this['on' + e.type];
      if (typeof own === 'function') call(own);
      for (const x of [...(this.#on.get(e.type) ?? [])]) {
        if (e.stopped) break;
        if (x.once) this.removeEventListener(e.type, x.f);
        call(x.f);
      }
      return !e.defaultPrevented;
    }
  }

  const make = Symbol('make');
  class AbortSignal extends EventTarget {
    aborted = false;
    reason = undefined;
    onabort = null;
    [make](reason) {
      if (this.aborted) return;
      this.aborted = true;
      this.reason = reason === undefined ? aborted() : reason;
      this.dispatchEvent(new Event('abort'));
    }
    throwIfAborted() { if (this.aborted) throw this.reason; }
    static abort(reason) { const s = new AbortSignal(); s[make](reason); return s; }
    static timeout(ms) {
      const s = new AbortSignal();
      setTimeout(() => s[make](new DOMException('The operation timed out.', 'TimeoutError')), ms);
      return s;
    }
    static any(list) {
      const s = new AbortSignal();
      for (const o of list) {
        if (o.aborted) { s[make](o.reason); break; }
        o.addEventListener('abort', () => s[make](o.reason), { once: true });
      }
      return s;
    }
  }
  class AbortController {
    signal = new AbortSignal();
    abort(reason) { this.signal[make](reason); }
  }

  // --- Timers ----------------------------------------------------------------------

  const timers = new Map();
  let timerIds = 0;
  const arm = (id, ms) => post({ t: 'timer', id, ms: Math.max(0, Math.min(Number(ms) || 0, 2 ** 31 - 1)) });
  const timer = (f, ms, every, a) => {
    if (typeof f !== 'function') throw new TypeError('a timer needs a function');
    const id = ++timerIds;
    timers.set(id, { f, a, every: every ? Math.max(1, Number(ms) || 0) : 0 });
    arm(id, ms);
    return id;
  };
  const fire = (id) => {
    const t = timers.get(id);
    if (!t) return;
    if (t.every) arm(id, t.every); else timers.delete(id);
    try { t.f(...t.a); } catch (e) { problem(e); }
  };
  const setTimeout = (f, ms, ...a) => timer(f, ms, false, a);
  const setInterval = (f, ms, ...a) => timer(f, ms, true, a);
  const clear = (id) => { if (timers.delete(id)) post({ t: 'clear', id }); };

  // --- URL ------------------------------------------------------------------------------

  const plus = (s) => encodeURIComponent(s).replace(/%20/g, '+').replace(/[!'()~]/g, (c) => '%' + c.charCodeAt(0).toString(16).toUpperCase());
  const unplus = (s) => {
    s = s.replace(/\+/g, ' ');
    if (!s.includes('%')) return s;
    const b = encode(s), to = new Uint8Array(b.length);
    let n = 0;
    for (let i = 0; i < b.length; i++) {
      const h = b[i] === 37 && i + 2 < b.length ? String.fromCharCode(b[i + 1], b[i + 2]) : '';
      if (/^[0-9a-f]{2}$/i.test(h)) { to[n++] = parseInt(h, 16); i += 2; } else to[n++] = b[i];
    }
    return decode(to.subarray(0, n), false);
  };
  class URLSearchParams {
    #list = [];
    #changed = null;
    constructor(init = '', changed = null) {
      if (typeof init === 'object' && init !== null) {
        for (const [k, v] of typeof init[Symbol.iterator] === 'function' ? init : Object.entries(init)) this.#list.push([String(k), String(v)]);
      } else {
        for (const p of String(init).replace(/^\?/, '').split('&')) {
          if (!p) continue;
          const i = p.indexOf('=');
          this.#list.push(i < 0 ? [unplus(p), ''] : [unplus(p.slice(0, i)), unplus(p.slice(i + 1))]);
        }
      }
      if (typeof changed === 'function') this.#changed = changed;
    }
    #tell() { this.#changed?.(this.toString()); }
    get size() { return this.#list.length; }
    append(k, v) { this.#list.push([String(k), String(v)]); this.#tell(); }
    delete(k, v) { this.#list = this.#list.filter((p) => p[0] !== String(k) || (v !== undefined && p[1] !== String(v))); this.#tell(); }
    get(k) { return this.#list.find((p) => p[0] === String(k))?.[1] ?? null; }
    getAll(k) { return this.#list.filter((p) => p[0] === String(k)).map((p) => p[1]); }
    has(k, v) { return this.#list.some((p) => p[0] === String(k) && (v === undefined || p[1] === String(v))); }
    set(k, v) {
      const i = this.#list.findIndex((p) => p[0] === String(k));
      if (i < 0) this.#list.push([String(k), String(v)]);
      else this.#list = this.#list.filter((p, j) => p[0] !== String(k) || j === i).map((p) => (p[0] === String(k) ? [p[0], String(v)] : p));
      this.#tell();
    }
    sort() { this.#list.sort((a, b) => (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0)); this.#tell(); }
    forEach(f, self) { for (const [k, v] of this.#list) f.call(self, v, k, this); }
    *entries() { for (const p of this.#list) yield [p[0], p[1]]; }
    *keys() { for (const p of this.#list) yield p[0]; }
    *values() { for (const p of this.#list) yield p[1]; }
    [Symbol.iterator]() { return this.entries(); }
    toString() { return this.#list.map(([k, v]) => plus(k) + '=' + plus(v)).join('&'); }
  }
  class URL {
    #p; #q = null;
    constructor(url, base) {
      this.#p = urlParts(String(url), base === undefined ? undefined : String(base));
      if (!this.#p) throw new TypeError(`Invalid URL: ${url}`);
    }
    static canParse(url, base) { return !!urlParts(String(url), base === undefined ? undefined : String(base)); }
    static parse(url, base) { try { return new URL(url, base); } catch { return null; } }
    #set(change) {
      const p = { ...this.#p, ...change };
      const auth = p.username || p.password ? p.username + (p.password ? ':' + p.password : '') + '@' : '';
      const next = urlParts(p.protocol + (p.host !== null ? '//' + auth + p.host : '') + p.pathname + p.search + p.hash);
      if (next) this.#p = next;
      if (!('search' in change) || change.fromParams !== true) this.#q = null;
    }
    get href() { return this.#p.href; }
    set href(v) { const p = urlParts(String(v)); if (!p) throw new TypeError(`Invalid URL: ${v}`); this.#p = p; this.#q = null; }
    get origin() { return this.#p.origin; }
    get protocol() { return this.#p.protocol; }
    set protocol(v) { this.#set({ protocol: String(v).replace(/:.*$/, '') + ':' }); }
    get username() { return this.#p.username; }
    set username(v) { this.#set({ username: encodeURIComponent(v) }); }
    get password() { return this.#p.password; }
    set password(v) { this.#set({ password: encodeURIComponent(v) }); }
    get host() { return this.#p.host ?? ''; }
    set host(v) { v = String(v); this.#set({ host: /:\d+$/.test(v) || !this.#p.port ? v : v + ':' + this.#p.port }); }
    get hostname() { return this.#p.hostname; }
    set hostname(v) { this.#set({ host: String(v) + (this.#p.port ? ':' + this.#p.port : '') }); }
    get port() { return this.#p.port; }
    set port(v) { this.#set({ host: this.#p.hostname + (String(v) ? ':' + v : '') }); }
    get pathname() { return this.#p.pathname; }
    set pathname(v) { v = String(v); this.#set({ pathname: (v.startsWith('/') ? v : '/' + v).replace(/\?/g, '%3F').replace(/#/g, '%23') }); }
    get search() { return this.#p.search; }
    set search(v) { v = String(v).replace(/^\?/, ''); this.#set({ search: v ? '?' + v.replace(/#/g, '%23') : '' }); }
    get hash() { return this.#p.hash; }
    set hash(v) { v = String(v).replace(/^#/, ''); this.#set({ hash: v ? '#' + v : '' }); }
    get searchParams() {
      return (this.#q ??= new URLSearchParams(this.#p.search, (s) => this.#set({ search: s ? '?' + s : '', fromParams: true })));
    }
    toString() { return this.#p.href; }
    toJSON() { return this.#p.href; }
  }

  // --- Blob, streams, bodies ---------------------------------------------------------------

  class ReadableStream {
    #source; #queue = []; #wait = []; #ended = false; #error; #failed = false; #pulling = false; #fed = false; #control;
    locked = false;
    constructor(source = {}) {
      this.#source = source;
      this.#control = {
        desiredSize: 1,
        enqueue: (v) => {
          this.#fed = true;
          const w = this.#wait.shift();
          if (w) w[0]({ value: v, done: false }); else this.#queue.push(v);
          if (this.#wait.length) this.#pull();
        },
        close: () => { this.#ended = true; for (const w of this.#wait.splice(0)) w[0]({ value: undefined, done: true }); },
        error: (e) => { this.#failed = true; this.#error = e; for (const w of this.#wait.splice(0)) w[1](e); },
      };
      source.start?.(this.#control);
    }
    async #pull() {
      if (this.#pulling || this.#ended || this.#failed || !this.#source.pull) return;
      this.#pulling = true;
      this.#fed = false;
      try { await this.#source.pull(this.#control); } catch (e) { this.#control.error(e); }
      this.#pulling = false;
      if (this.#fed && this.#wait.length) this.#pull();
    }
    #read() {
      if (this.#queue.length) return Promise.resolve({ value: this.#queue.shift(), done: false });
      if (this.#failed) return Promise.reject(this.#error);
      if (this.#ended) return Promise.resolve({ value: undefined, done: true });
      return new Promise((a, b) => { this.#wait.push([a, b]); this.#pull(); });
    }
    async cancel(reason) { this.#queue = []; this.#ended = true; await this.#source.cancel?.(reason); }
    getReader() {
      if (this.locked) throw new TypeError('the stream is locked');
      this.locked = true;
      return {
        read: () => this.#read(),
        releaseLock: () => { this.locked = false; },
        cancel: (r) => this.cancel(r),
        closed: new Promise(() => {}),
      };
    }
    async *[Symbol.asyncIterator]() {
      const r = this.getReader();
      try { for (;;) { const { value, done } = await r.read(); if (done) return; yield value; } } finally { r.releaseLock(); }
    }
    values() { return this[Symbol.asyncIterator](); }
  }
  const streamOf = (bytes) => {
    let i = 0;
    return new ReadableStream({
      pull(c) {
        if (i >= bytes.length) return c.close();
        c.enqueue(bytes.slice(i, i + 65536));
        i += 65536;
      },
    });
  };
  const drain = async (stream) => {
    const parts = [];
    for await (const c of stream) parts.push(typeof c === 'string' ? encode(c) : view(c));
    return join(parts);
  };

  class Blob {
    #b; #type;
    constructor(parts = [], { type = '' } = {}) {
      this.#b = join([...parts].map((p) => (p instanceof Blob ? p.#b : isBuffer(p) ? view(p) : encode(String(p)))));
      this.#type = String(type).toLowerCase();
    }
    get size() { return this.#b.length; }
    get type() { return this.#type; }
    async arrayBuffer() { return exact(this.#b); }
    async bytes() { return new Uint8Array(exact(this.#b)); }
    async text() { return decode(this.#b, false); }
    stream() { return streamOf(this.#b); }
    slice(from, to, type) { const b = new Blob([], { type }); b.#b = this.#b.slice(from, to); return b; }
    static bytesOf(b) { return b.#b; }
  }
  const blobBytes = Blob.bytesOf;
  delete Blob.bytesOf;
  class File extends Blob {
    constructor(parts, name, o = {}) { super(parts, o); this.name = String(name); this.lastModified = o.lastModified ?? Date.now(); }
  }
  class FormData {
    #list = [];
    append(k, v, name) { this.#list.push([String(k), v instanceof Blob ? new File([v], name ?? v.name ?? 'blob', { type: v.type }) : String(v)]); }
    set(k, v, name) { this.delete(k); this.append(k, v, name); }
    delete(k) { this.#list = this.#list.filter((p) => p[0] !== String(k)); }
    get(k) { return this.#list.find((p) => p[0] === String(k))?.[1] ?? null; }
    getAll(k) { return this.#list.filter((p) => p[0] === String(k)).map((p) => p[1]); }
    has(k) { return this.#list.some((p) => p[0] === String(k)); }
    *entries() { for (const p of this.#list) yield [p[0], p[1]]; }
    *keys() { for (const p of this.#list) yield p[0]; }
    *values() { for (const p of this.#list) yield p[1]; }
    forEach(f, self) { for (const [k, v] of this.#list) f.call(self, v, k, this); }
    [Symbol.iterator]() { return this.entries(); }
  }
  const quote = (s) => s.replace(/\r\n|\r|\n/g, '%0D%0A').replace(/"/g, '%22');
  const multipart = (form) => {
    const edge = '----batiyao' + [...new Uint8Array(random(16))].map((b) => b.toString(16).padStart(2, '0')).join('');
    const parts = [];
    for (const [k, v] of form) {
      parts.push(encode(`--${edge}\r\nContent-Disposition: form-data; name="${quote(k)}"`));
      if (v instanceof Blob) parts.push(encode(`; filename="${quote(v.name)}"\r\nContent-Type: ${v.type || 'application/octet-stream'}\r\n\r\n`), blobBytes(v));
      else parts.push(encode('\r\n\r\n' + v.replace(/\r\n|\r|\n/g, '\r\n')));
      parts.push(encode('\r\n'));
    }
    parts.push(encode(`--${edge}--\r\n`));
    return [join(parts), 'multipart/form-data; boundary=' + edge];
  };
  // bodyOf is a body's bytes (or a promise of them) and the type it implies.
  const bodyOf = (b) => {
    if (b === null || b === undefined) return [null, null];
    if (typeof b === 'string') return [encode(b), 'text/plain;charset=UTF-8'];
    if (isBuffer(b)) return [new Uint8Array(exact(b)), null];
    if (b instanceof Blob) return [blobBytes(b), b.type || null];
    if (b instanceof URLSearchParams) return [encode(b.toString()), 'application/x-www-form-urlencoded;charset=UTF-8'];
    if (b instanceof FormData) return multipart(b);
    if (b instanceof ReadableStream) return [drain(b), null];
    return [encode(String(b)), 'text/plain;charset=UTF-8'];
  };

  const field = /^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/;
  class Headers {
    #list = [];
    constructor(init) {
      if (init === undefined || init === null) return;
      for (const [k, v] of typeof init[Symbol.iterator] === 'function' ? init : Object.entries(init)) this.append(k, v);
    }
    append(k, v) {
      k = String(k);
      if (!field.test(k)) throw new TypeError(`Invalid header name: ${k}`);
      v = String(v).trim();
      if (/[\0\r\n]/.test(v)) throw new TypeError(`Invalid header value for ${k}`);
      this.#list.push([k, v]);
    }
    set(k, v) { this.delete(k); this.append(k, v); }
    delete(k) { k = String(k).toLowerCase(); this.#list = this.#list.filter((p) => p[0].toLowerCase() !== k); }
    #all(k) { k = String(k).toLowerCase(); return this.#list.filter((p) => p[0].toLowerCase() === k).map((p) => p[1]); }
    get(k) { const v = this.#all(k); return v.length ? v.join(', ') : null; }
    getSetCookie() { return this.#all('set-cookie'); }
    has(k) { return this.#all(k).length > 0; }
    *entries() {
      const names = [...new Set(this.#list.map((p) => p[0].toLowerCase()))].sort();
      for (const n of names) {
        if (n === 'set-cookie') for (const v of this.#all(n)) yield [n, v];
        else yield [n, this.get(n)];
      }
    }
    *keys() { for (const p of this.entries()) yield p[0]; }
    *values() { for (const p of this.entries()) yield p[1]; }
    forEach(f, self) { for (const [k, v] of this.entries()) f.call(self, v, k, this); }
    [Symbol.iterator]() { return this.entries(); }
    // raw is every header as it was written, for sending.
    static raw(h) { return h.#list; }
  }
  const rawHeaders = Headers.raw;
  delete Headers.raw;

  class Body {
    #bytes = null; #stream = null; #used = false;
    [make](b) {
      const [bytes, type] = bodyOf(b);
      this.#bytes = bytes;
      return type;
    }
    get bodyUsed() { return this.#used; }
    get body() {
      if (this.#bytes === null) return null;
      return (this.#stream ??= new ReadableStream({
        pull: async (c) => {
          const b = await this.#take();
          for (let i = 0; i < b.length; i += 65536) c.enqueue(b.slice(i, i + 65536));
          c.close();
        },
      }));
    }
    async #take() {
      if (this.#used) throw new TypeError('the body was already read');
      if (this.#bytes === null) return new Uint8Array(0);
      this.#used = true;
      const b = await this.#bytes;
      this.#bytes = new Uint8Array(0);
      return b;
    }
    async arrayBuffer() { const b = await this.#take(); return b.byteLength === b.buffer.byteLength ? b.buffer : exact(b); }
    async bytes() { return this.#take(); }
    async text() { const s = decode(await this.#take(), false); return s.charCodeAt(0) === 0xfeff ? s.slice(1) : s; }
    async json() { return parse(await this.text()); }
    async blob() { return new Blob([await this.#take()], { type: this.headers.get('content-type') ?? '' }); }
    async formData() {
      const type = this.headers.get('content-type') ?? '';
      if (!/^application\/x-www-form-urlencoded/i.test(type)) throw new TypeError('only a urlencoded form can be read here');
      const f = new FormData();
      for (const [k, v] of new URLSearchParams(await this.text())) f.append(k, v);
      return f;
    }
    static copy(from, to) {
      if (from.#used) throw new TypeError('the body was already read');
      to.#bytes = from.#bytes;
    }
    static take(b) { return b.#take(); }
    static has(b) { return b.#bytes !== null; }
  }
  const { copy: copyBody, take: takeBody, has: hasBody } = Body;
  delete Body.copy; delete Body.take; delete Body.has;

  // Addresses are relative to the plugin's own files, which are at a site
  // that is nowhere else.
  const home = 'https://plugin.invalid';
  const addressOf = (x) => {
    const u = URL.parse(x, home + '/');
    if (!u) throw new TypeError('That address is not valid.');
    return u;
  };

  class Request extends Body {
    constructor(input, init) {
      super();
      init ??= {};
      const from = input instanceof Request ? input : null;
      this.url = from ? from.url : addressOf(input).href;
      this.method = String(init.method ?? from?.method ?? 'GET').toUpperCase();
      this.headers = new Headers(init.headers ?? (from ? rawHeaders(from.headers) : undefined));
      this.redirect = init.redirect ?? from?.redirect ?? 'follow';
      this.signal = init.signal ?? from?.signal ?? new AbortSignal();
      if (init.body !== undefined && init.body !== null) {
        if (this.method === 'GET' || this.method === 'HEAD') throw new TypeError(`a ${this.method} request can't have a body`);
        const type = this[make](init.body);
        if (type && !this.headers.has('content-type')) this.headers.set('Content-Type', type);
      } else if (from) copyBody(from, this);
    }
    clone() { return new Request(this); }
  }
  const noBody = new Set([101, 204, 205, 304]);
  class Response extends Body {
    constructor(body = null, init) {
      super();
      init ??= {};
      this.status = init.status ?? 200;
      this.statusText = init.statusText ?? '';
      this.headers = new Headers(init.headers instanceof Headers ? rawHeaders(init.headers) : init.headers);
      this.url = '';
      this.redirected = false;
      this.type = 'default';
      const type = this[make](noBody.has(this.status) ? null : body);
      if (type && !this.headers.has('content-type')) this.headers.set('Content-Type', type);
    }
    get ok() { return this.status >= 200 && this.status < 300; }
    clone() {
      const r = new Response(null, { status: this.status, statusText: this.statusText, headers: this.headers });
      r.url = this.url;
      r.redirected = this.redirected;
      copyBody(this, r);
      return r;
    }
    static json(v, init = {}) {
      const r = new Response(stringify(v), init);
      if (!new Headers(init.headers).has('content-type')) r.headers.set('Content-Type', 'application/json');
      return r;
    }
    static error() { const r = new Response(null, { status: 200 }); r.status = 0; r.type = 'error'; return r; }
    static redirect(url, status = 302) { return new Response(null, { status, headers: { Location: String(url) } }); }
  }

  // ownFile answers fetch('dist/words.json') with a file of the plugin's.
  const ownFile = async (path, method) => {
    const { v, buf } = method === 'GET' || method === 'HEAD' ? await ask({ t: 'own', path }) : {};
    if (!v) return new Response(null, { status: 404, statusText: 'Not Found' });
    const a = new Response(null, { status: 200, headers: { 'Content-Type': v } });
    if (method === 'GET') a[make](buf);
    return a;
  };

  const fetch = async (input, init) => {
    init = { ...init };
    const method = String(init.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
    if (method === 'GET' || method === 'HEAD') delete init.body; // as on phones: left out, not an error
    const r = new Request(input, init);
    r.signal.throwIfAborted();
    const at = new URL(r.url);
    if (at.origin === home) return ownFile(decodeURIComponent(at.pathname.replace(/^\//, '')), method);
    const body = hasBody(r) ? exact(await takeBody(r)) : undefined;
    r.signal.throwIfAborted();
    const m = { t: 'fetch', url: r.url, method, headers: [...r.headers], redirect: String(r.redirect) };
    let off;
    const stop = new Promise((_, no) => {
      off = () => { post({ t: 'abort', id: m.id }); no(r.signal.reason); };
      r.signal.addEventListener('abort', off, { once: true });
    });
    stop.catch(() => {});
    try {
      const { v, buf } = await Promise.race([ask(m, body), stop]);
      if (!(v.status >= 200 && v.status <= 599)) throw new TypeError(`The site answered ${v.status}.`);
      const a = new Response(null, { status: v.status, statusText: v.statusText, headers: v.headers });
      if (buf?.byteLength && method !== 'HEAD' && !noBody.has(v.status)) a[make](buf);
      a.url = v.url;
      a.redirected = !!v.redirected;
      a.type = 'basic';
      return a;
    } finally {
      r.signal.removeEventListener('abort', off);
    }
  };

  // --- WebSocket -------------------------------------------------------------------------------

  const tell = Symbol('tell');
  const sockets = new Map();
  let socketIds = 0;
  class WebSocket extends EventTarget {
    static CONNECTING = 0; static OPEN = 1; static CLOSING = 2; static CLOSED = 3;
    CONNECTING = 0; OPEN = 1; CLOSING = 2; CLOSED = 3;
    onopen = null; onmessage = null; onerror = null; onclose = null;
    binaryType = 'blob';
    readyState = 0;
    bufferedAmount = 0;
    protocol = '';
    extensions = '';
    #id = ++socketIds;
    constructor(url, protocols = [], { headers } = {}) {
      super();
      const u = URL.parse(url);
      if (!u) throw new DOMException(`"${url}" is not a valid address.`, 'SyntaxError');
      if (u.protocol === 'https:') u.protocol = 'wss:';
      const origin = `${u.protocol}//${u.host}`.toLowerCase();
      // A refusal is thrown here at once, and is in the list of connections.
      const tried = (why, name) => {
        post({ t: 'wstried', url: origin, why });
        return new DOMException(why[0].toUpperCase() + why.slice(1) + '.', name);
      };
      if (u.protocol !== 'wss:') throw tried('only wss:// addresses can be reached', 'SyntaxError');
      if (u.hash) throw new DOMException('A WebSocket address has no #fragment.', 'SyntaxError');
      if (!hosts.includes(origin)) throw tried(`${origin} is not in allowed_hosts`, 'SecurityError');
      this.url = u.href;
      const list = typeof protocols === 'string' ? [protocols] : [...protocols].map(String);
      if (new Set(list).size !== list.length || !list.every((p) => field.test(p))) throw new DOMException('Those protocols are not valid.', 'SyntaxError');
      sockets.set(this.#id, this);
      post({ t: 'ws', id: this.#id, url: this.url, protocols: list, headers: [...new Headers(headers)] });
    }
    send(data) {
      if (this.readyState === 0) throw new DOMException('It is still connecting.', 'InvalidStateError');
      if (this.readyState !== 1) return;
      const text = !(data instanceof Blob) && !isBuffer(data);
      const b = text ? encode(String(data)) : data instanceof Blob ? blobBytes(data) : view(data);
      this.bufferedAmount += b.length;
      post({ t: 'wssend', id: this.#id, text }, exact(b));
    }
    close(code, reason = '') {
      if (code !== undefined) code = Math.trunc(Number(code));
      if (code !== undefined && code !== 1000 && !(code >= 3000 && code <= 4999)) throw new DOMException('A close code is 1000 or 3000 to 4999.', 'InvalidAccessError');
      if (encode(String(reason)).length > 123) throw new DOMException('A close reason is 123 bytes at most.', 'SyntaxError');
      if (this.readyState >= 2) return;
      this.readyState = 2;
      post({ t: 'wsclose', id: this.#id, code: code ?? 1000, reason: String(reason) });
    }
    [tell](m, buf) {
      switch (m.e) {
        case 'open':
          if (this.readyState !== 0) return;
          this.readyState = 1;
          this.protocol = m.protocol ?? '';
          return this.dispatchEvent(new Event('open'));
        case 'sent': this.bufferedAmount = Math.max(0, this.bufferedAmount - m.n); return;
        case 'message': {
          if (this.readyState !== 1) return;
          const b = buf ?? new ArrayBuffer(0);
          const data = m.text ? decode(new Uint8Array(b), false) : this.binaryType === 'arraybuffer' ? b : new Blob([b]);
          return this.dispatchEvent(new MessageEvent('message', { data, origin: new URL(this.url).origin }));
        }
        case 'error': return this.dispatchEvent(new Event('error'));
        case 'close':
          sockets.delete(this.#id);
          this.readyState = 3;
          // status is a failed upgrade's, 0 when there was no answer at all.
          return this.dispatchEvent(Object.assign(new CloseEvent('close', m), { status: m.status ?? (m.code === 1006 ? 0 : undefined) }));
      }
    }
  }

  // --- crypto -------------------------------------------------------------------------------------

  const handles = new WeakMap();
  class CryptoKey {
    constructor(token, info) {
      if (token !== make) throw new TypeError('Illegal constructor');
      handles.set(this, info.handle);
      this.type = info.type;
      this.extractable = info.extractable;
      this.algorithm = info.algorithm;
      if (info.algorithm.publicExponent) this.algorithm.publicExponent = new Uint8Array(info.algorithm.publicExponent);
      this.usages = info.usages;
      Object.freeze(this);
    }
  }
  // An algorithm's own parameters, its buffers sent as bytes after the data.
  const bufferParams = ['iv', 'additionalData', 'salt', 'info', 'counter', 'label', 'publicExponent'];
  const crypt = async (op, alg, key, more = {}, data = []) => {
    const a = typeof alg === 'string' ? { name: alg } : { ...alg };
    const m = { t: 'crypto', op, alg: { name: String(a.name ?? '') }, ...more };
    const hash = a.hash ?? undefined;
    if (hash !== undefined) m.alg.hash = typeof hash === 'string' ? hash : hash.name;
    for (const k of ['length', 'iterations', 'tagLength', 'namedCurve', 'saltLength', 'modulusLength']) if (a[k] !== undefined) m.alg[k] = a[k];
    if (a.public !== undefined) m.public = handles.get(a.public);
    if (key !== undefined) {
      m.key = handles.get(key);
      if (m.key === undefined) throw new TypeError('not a CryptoKey');
    }
    const parts = data.map(view);
    m.parts = parts.map((p) => p.length);
    m.params = {};
    for (const k of bufferParams) {
      if (a[k] === undefined) continue;
      m.params[k] = parts.length;
      parts.push(view(a[k]));
      m.parts.push(parts.at(-1).length);
    }
    return ask(m, join(parts).buffer);
  };
  const keyOf = ({ v }) => (v.publicKey ? { publicKey: new CryptoKey(make, v.publicKey), privateKey: new CryptoKey(make, v.privateKey) } : new CryptoKey(make, v));
  const lengthOf = (alg) => {
    const a = typeof alg === 'string' ? { name: alg } : alg;
    const n = String(a.name).toUpperCase();
    if (n === 'HKDF' || n === 'PBKDF2') return null;
    if (a.length) return a.length;
    if (n === 'HMAC') return /1$/.test(typeof a.hash === 'string' ? a.hash : a.hash.name) || /256$/.test(typeof a.hash === 'string' ? a.hash : a.hash.name) ? 512 : 1024;
    throw new TypeError('the derived key needs a length');
  };
  const subtle = {
    digest: async (alg, data) => (await crypt('digest', alg, undefined, {}, [data])).buf,
    generateKey: async (alg, extractable, usages) => keyOf(await crypt('generate', alg, undefined, { extractable: !!extractable, usages: [...usages] })),
    importKey: async (format, data, alg, extractable, usages) =>
      keyOf(await crypt('import', alg, undefined, { format, extractable: !!extractable, usages: [...usages], jwk: format === 'jwk' ? data : undefined }, format === 'jwk' ? [] : [data])),
    exportKey: async (format, key) => { const { v, buf } = await crypt('export', '', key, { format }); return format === 'jwk' ? v : buf; },
    sign: async (alg, key, data) => (await crypt('sign', alg, key, {}, [data])).buf,
    verify: async (alg, key, signature, data) => (await crypt('verify', alg, key, {}, [data, signature])).v,
    encrypt: async (alg, key, data) => (await crypt('encrypt', alg, key, {}, [data])).buf,
    decrypt: async (alg, key, data) => (await crypt('decrypt', alg, key, {}, [data])).buf,
    deriveBits: async (alg, key, length = null) => (await crypt('derive', alg, key, { bits: length })).buf,
    deriveKey: async (alg, key, to, extractable, usages) => {
      const bits = await crypt('derive', alg, key, { bits: lengthOf(to), forKey: true });
      return subtle.importKey('raw', bits.buf, to, extractable, usages);
    },
    wrapKey: async (format, key, by, alg) => {
      const k = await subtle.exportKey(format, key);
      return (await crypt('encrypt', alg, by, { forKey: true }, [format === 'jwk' ? encode(stringify(k)) : k])).buf;
    },
    unwrapKey: async (format, wrapped, by, alg, of, extractable, usages) => {
      const { buf } = await crypt('decrypt', alg, by, { forKey: true }, [wrapped]);
      return subtle.importKey(format, format === 'jwk' ? parse(decode(new Uint8Array(buf))) : buf, of, extractable, usages);
    },
  };
  const crypto = {
    subtle,
    getRandomValues(a) {
      if (!ArrayBuffer.isView(a) || a instanceof DataView || a instanceof Float32Array || a instanceof Float64Array) throw new TypeError('getRandomValues needs an integer typed array');
      if (a.byteLength > 65536) throw new DOMException('at most 65536 bytes at once', 'QuotaExceededError');
      if (a.byteLength) view(a).set(new Uint8Array(random(a.byteLength)));
      return a;
    },
    randomUUID() {
      const b = new Uint8Array(random(16));
      b[6] = (b[6] & 15) | 64;
      b[8] = (b[8] & 63) | 128;
      const h = [...b].map((x) => x.toString(16).padStart(2, '0')).join('');
      return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
    },
  };

  // --- structuredClone, console ---------------------------------------------------------------------

  const structuredClone = (x) => {
    const seen = new Map();
    const go = (v) => {
      if (typeof v === 'function' || typeof v === 'symbol') throw new DOMException(`${String(v)} could not be cloned.`, 'DataCloneError');
      if (typeof v !== 'object' || v === null) return v;
      if (seen.has(v)) return seen.get(v);
      const keep = (c) => { seen.set(v, c); return c; };
      if (v instanceof Date) return keep(new Date(v));
      if (v instanceof RegExp) return keep(new RegExp(v.source, v.flags));
      if (v instanceof ArrayBuffer) return keep(v.slice(0));
      if (v instanceof DataView) return keep(new DataView(go(v.buffer), v.byteOffset, v.byteLength));
      if (ArrayBuffer.isView(v)) return keep(new v.constructor(go(v.buffer), v.byteOffset, v.length));
      if (v instanceof Blob) return keep(v);
      if (v instanceof Map) { const c = keep(new Map()); for (const [k, w] of v) c.set(go(k), go(w)); return c; }
      if (v instanceof Set) { const c = keep(new Set()); for (const w of v) c.add(go(w)); return c; }
      if (v instanceof Error) { const c = keep(new (g[v.name] ?? Error)(v.message)); c.stack = v.stack; return c; }
      const c = keep(Array.isArray(v) ? new Array(v.length) : {});
      for (const k of Object.keys(v)) c[k] = go(v[k]);
      return c;
    };
    return go(x);
  };

  const words = (a) => a.map((x) => {
    if (typeof x === 'string') return x;
    if (x instanceof Error) return `${x.name}: ${x.message}`;
    try { return typeof x === 'object' ? stringify(x) : String(x); } catch { return String(x); }
  }).join(' ').slice(0, 4000);
  const logs = (level) => (...a) => post({ t: 'log', level, text: words(a) });
  const console = { log: logs('log'), info: logs('log'), debug: logs('debug'), trace: logs('debug'), warn: logs('warn'), error: logs('error'),
    assert: (ok, ...a) => { if (!ok) logs('error')('Assertion failed:', ...a); }, table: logs('log'), dir: logs('log'),
    group: logs('log'), groupCollapsed: logs('log'), groupEnd() {}, time() {}, timeEnd() {}, timeLog() {}, count() {}, countReset() {}, clear() {} };

  // --- batiyao.plugin ----------------------------------------------------------------------------------

  let handler = null, early = [], config = Object.freeze({}), storage = false, hosts = [];
  const run = async (id, m) => {
    if (!handler) { early.push([id, m]); return; }
    try {
      const a = await handler(m);
      if (id !== 0) post({ t: 'answer', id, m: a ?? null });
    } catch (e) {
      if (id !== 0) post({ t: 'answer', id, failed: words([e]) }); else problem(e);
    }
  };
  // begin gives the plugin what its spec version has.
  const begin = (m) => {
    config = Object.freeze(m.config);
    storage = m.storage;
    hosts = m.hosts;
    const plugin = {
      serve(f) {
        if (typeof f !== 'function') throw new TypeError('batiyao.plugin.serve needs a function');
        const first = !handler;
        handler = f;
        if (first) post({ t: 'serving' });
        for (const [id, m] of early.splice(0)) run(id, m);
      },
      get config() { return config; },
    };
    if (m.spec >= '1.1') { Object.assign(plugin, { storage: store, notify }); define({ WebSocket }); }
    if (m.spec >= '1.2') Object.assign(plugin, signIns);
    if (m.spec >= '1.3') plugin.files = files;
    Object.defineProperty(g, 'batiyao', { value: Object.freeze({ plugin: Object.freeze(plugin) }), enumerable: true });
  };

  const keep = async (op, key, value) => {
    if (!storage) throw new Error("storage isn't declared");
    return (await ask({ t: 'storage', op, key, value })).v;
  };
  const store = Object.freeze({
    get: async (k) => (await keep('get', String(k))) ?? null,
    set: async (k, v) => { await keep('set', String(k), String(v)); },
    delete: async (k) => { await keep('delete', String(k)); },
    keys: async () => keep('keys'),
  });
  const notify = (m) => {
    if (typeof m !== 'object' || typeof m?.method !== 'string') throw new TypeError('batiyao.plugin.notify needs an MCP notification.');
    post({ t: 'notify', m });
  };
  // The engine does all of a sign-in: the plugin only learns whether the
  // person is signed in, never a token.
  const signInAsk = async (op, id) => {
    if (typeof id !== 'string' || !id) throw new TypeError('A sign-in id is needed.');
    return (await ask({ t: 'signin', op, which: id })).v;
  };
  const signIns = {
    signIn: async (id) => (await signInAsk('in', id)) === true,
    signedIn: async (id) => (await signInAsk('status', id)) === true,
    signOut: async (id) => { await signInAsk('out', id); },
  };

  const piece = 4 << 20;
  const openFile = async (meta) => {
    const { mimeType, name } = meta ?? {};
    const f = (await ask({ t: 'fopen', mimeType: String(mimeType), name: typeof name === 'string' ? name : undefined })).v;
    let closed = false, last = Promise.resolve();
    // Pieces go one after another, in the order they were given.
    const next = (f) => {
      const done = last.then(f);
      last = done.catch(() => {});
      return done;
    };
    const stillOpen = () => { if (closed) throw new TypeError('files: already closed'); };
    return Object.freeze({
      async write(chunk) {
        stillOpen();
        if (!(chunk instanceof Blob) && !isBuffer(chunk)) throw new TypeError('files: write takes an ArrayBuffer, a typed array or a Blob');
        const b = chunk instanceof Blob ? blobBytes(chunk) : view(chunk);
        return next(async () => {
          for (let i = 0; i < b.length; i += piece) await ask({ t: 'fwrite', f }, exact(b.subarray(i, i + piece)));
        });
      },
      async close() {
        stillOpen();
        closed = true;
        return next(async () => (await ask({ t: 'fclose', f })).v);
      },
      abort() {
        if (closed) return;
        closed = true;
        next(() => ask({ t: 'fabort', f })).catch(() => {});
      },
    });
  };
  const files = Object.freeze({
    open: openFile,
    async put(data, meta) {
      const f = await openFile(meta);
      try {
        if (typeof data?.getReader === 'function') {
          const r = data.getReader();
          for (;;) {
            const { value, done } = await r.read();
            if (done) break;
            await f.write(value);
          }
        } else await f.write(data);
        return await f.close();
      } catch (e) {
        f.abort();
        throw e;
      }
    },
  });

  // Uint8Array.from(atob(s), (c) => c.charCodeAt(0)) is how most code reads
  // base64. The language's own way makes a list of every character first,
  // some 40 times the data; this one doesn't.
  const { from } = Object.getPrototypeOf(Uint8Array);
  Object.defineProperty(Uint8Array, 'from', {
    value: function (source, map, self) {
      if (this !== Uint8Array || typeof source !== 'string' || typeof map !== 'function') return from.call(this, source, map, self);
      const to = new Uint8Array(source.length);
      let n = 0;
      for (const c of source) { to[n] = map.call(self, c, n); n++; }
      return n === to.length ? to : to.slice(0, n);
    },
    writable: true, configurable: true,
  });

  // --- Close the rest off --------------------------------------------------------------------------------

  // No code but the plugin's own files: eval and the Function constructors
  // refuse, as in Batiyao's app.
  const refuse = () => { throw new EvalError('a plugin can\'t run code it makes or fetches'); };
  for (const f of [function () {}, async function () {}, function* () {}, async function* () {}]) {
    const proto = Object.getPrototypeOf(f);
    const C = function Function() { refuse(); };
    C.prototype = proto;
    if (proto.constructor === g.Function) define({ Function: C });
    Object.defineProperty(proto, 'constructor', { value: C, writable: false, configurable: false });
  }
  delete g.SharedArrayBuffer;
  delete g.Atomics;
  define({
    eval: refuse, self: g, console, setTimeout, setInterval, clearTimeout: clear, clearInterval: clear,
    TextEncoder, TextDecoder, Event, MessageEvent, CloseEvent, ErrorEvent, EventTarget, AbortSignal, AbortController,
    URL, URLSearchParams, ReadableStream, Blob, File, FormData, Headers, Request, Response, fetch, CryptoKey, crypto, structuredClone,
  });
  g.__batiyao = [dispatch, take, takeBuf];
})();
