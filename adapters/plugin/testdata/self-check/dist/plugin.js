// Batiyao plugin self-check (developer.batiyao.com/ai-plugins).
//
// One plugin that must give the same answers wherever plugins run: the phone
// app, a computer's AI Engine and the simulator. `self_check` tries every
// item of the page's list "What the sandbox gives you" and compares the
// result with a known answer. Plain JavaScript, no dependencies.
(() => {
  "use strict";
  const VERSION = "1.0.0";
  const HOST = "https://en.wikipedia.org";
  const enc = new TextEncoder();
  const dec = new TextDecoder();
  const hex = (b) => Array.from(new Uint8Array(b), (x) => x.toString(16).padStart(2, "0")).join("");
  const unhex = (s) => Uint8Array.from(s.match(/../g).map((x) => parseInt(x, 16)));
  const show = (v) => { try { return typeof v === "string" ? v : JSON.stringify(v) ?? String(v); } catch { return String(v); } };
  const same = (got, want, what = "answer") => {
    if (show(got) !== show(want)) throw new Error(`${what}: got ${show(got).slice(0, 120)}, expected ${show(want).slice(0, 120)}`);
  };
  const yes = (v, what) => { if (!v) throw new Error(what); };
  const refused = async (f, what, like) => {
    let e;
    try { await f(); } catch (err) { e = err; }
    yes(e, `${what} was not refused`);
    if (like) yes(like.test(String(e.message || e)), `${what}: refused with "${e.message || e}"`);
    return e;
  };
  const DATA = enc.encode("Batiyao नमस्ते");
  const KEY = Uint8Array.from({ length: 32 }, (_, i) => i);
  const IV = new Uint8Array(12).fill(7);
  const IV16 = new Uint8Array(16).fill(9);
  const sub = () => crypto.subtle;

  // [group, name, check]. A check throws, saying what was wrong.
  const checks = [
    // --- the language and the small things -------------------------------
    ["basics", "globalThis and self", () => { yes(globalThis === self, "self isn't globalThis"); }],
    ["basics", "no eval, no new Function", async () => {
      await refused(() => (0, eval)("1+1"), "eval");
      await refused(() => new Function("return 1")(), "new Function");
    }],
    ["basics", "BigInt, Unicode regular expressions, normalize", () => {
      same(String(2n ** 100n), "1267650600228229401496703205376");
      same("नमस्ते दुनिया".match(/\p{Letter}+/gu).length > 0, true);
      same("e\u0301".normalize("NFC"), "\u00e9");
    }],
    ["basics", "timers and queueMicrotask, in order", async () => {
      const seen = [];
      const t = setTimeout(() => seen.push("cancelled"), 1);
      clearTimeout(t);
      let n = 0;
      await new Promise((r) => {
        const i = setInterval(() => { if (++n === 3) { clearInterval(i); r(); } }, 2);
        setTimeout((a) => seen.push(a), 0, "timeout");
        queueMicrotask(() => seen.push("microtask"));
        seen.push("now");
      });
      same(seen, ["now", "microtask", "timeout"]);
      same(n, 3, "setInterval");
    }],
    ["basics", "structuredClone, atob, btoa, performance.now", () => {
      const a = { d: new Date(0), m: new Map([[1, new Uint8Array([1, 2])]]) };
      const b = structuredClone(a);
      yes(b !== a && b.d.getTime() === 0 && b.m.get(1)[1] === 2, "structuredClone");
      same(btoa(String.fromCharCode(0, 255, 16)), "AP8Q");
      same(atob("AP8Q").charCodeAt(1), 255);
      const t = performance.now();
      yes(typeof t === "number" && performance.now() >= t, "performance.now");
    }],
    ["basics", "TextEncoder and TextDecoder (UTF-8)", () => {
      same(hex(enc.encode("नमस्ते😀")), "e0a4a8e0a4aee0a4b8e0a58de0a4a4e0a587f09f9880");
      same(dec.decode(unhex("efbbbf41")), "A", "byte order mark");
      const d = new TextDecoder();
      same(d.decode(unhex("f09f"), { stream: true }) + d.decode(unhex("9880")), "😀", "a character split in two");
      same(dec.decode(unhex("41ff42")), "A\ufffdB", "a broken byte");
      let e; try { new TextDecoder("utf-8", { fatal: true }).decode(unhex("ff")); } catch (x) { e = x; }
      yes(e instanceof TypeError, "fatal: true didn't throw a TypeError");
    }],
    ["basics", "URL and URLSearchParams", () => {
      const u = new URL("../a b?q=1&q=नम#x", "https://Example.com:443/one/two/");
      same(u.href, "https://example.com/one/a%20b?q=1&q=%E0%A4%A8%E0%A4%AE#x");
      same(u.searchParams.getAll("q"), ["1", "नम"]);
      u.searchParams.append("z", "a+b c");
      same(u.search, "?q=1&q=%E0%A4%A8%E0%A4%AE&z=a%2Bb+c");
      same(String(new URLSearchParams({ a: "1", b: "x y" })), "a=1&b=x+y");
      same(new URL("https://xn--11b5bs3a9aj6g.example/").hostname, "xn--11b5bs3a9aj6g.example");
      let e; try { new URL("not an address"); } catch (x) { e = x; }
      yes(e instanceof TypeError, "a bad address didn't throw a TypeError");
    }],
    ["basics", "AbortController, Event, EventTarget, DOMException", () => {
      const c = new AbortController();
      let heard = 0;
      c.signal.addEventListener("abort", () => heard++, { once: true });
      c.abort();
      same([c.signal.aborted, heard, c.signal.reason.name], [true, 1, "AbortError"]);
      const t = new EventTarget();
      t.addEventListener("x", (e) => { heard = e.type; });
      t.dispatchEvent(new Event("x"));
      same(heard, "x");
      same(new DOMException("m", "SyntaxError").name, "SyntaxError");
    }],
    // --- the fetch family, without a network -----------------------------
    ["bodies", "Headers", () => {
      const h = new Headers({ "Content-Type": "text/plain", "X-A": "1" });
      h.append("x-a", "2");
      same(h.get("X-A"), "1, 2");
      same([...h].map(([k]) => k), ["content-type", "x-a"]);
    }],
    ["bodies", "Response, Request and Blob", async () => {
      const b = new Blob(["ab", new Uint8Array([99])], { type: "text/plain" });
      same([b.size, b.type, await b.text(), await b.slice(1, 2).text()], [3, "text/plain", "abc", "b"]);
      const r = new Response(JSON.stringify({ ok: 1 }), { status: 201, headers: { "X-B": "2" } });
      same([r.status, r.ok, r.headers.get("x-b"), await r.clone().text(), (await r.json()).ok], [201, true, "2", '{"ok":1}', 1]);
      const q = new Request(HOST + "/x", { method: "POST", body: "hi", headers: { "X-C": "3" } });
      same([q.method, q.url, q.headers.get("x-c"), await q.text()], ["POST", HOST + "/x", "3", "hi"]);
      same(hex(await new Response(new Uint8Array([1, 2])).arrayBuffer()), "0102");
    }],
    ["bodies", "FormData as a body", async () => {
      const f = new FormData();
      f.append("words", "नमस्ते");
      f.append("file", new Blob([new Uint8Array([1, 2, 3])], { type: "image/png" }), "a.png");
      const r = new Response(f);
      const type = r.headers.get("content-type") || "";
      yes(/^multipart\/form-data; ?boundary=/.test(type), `its type is "${type}"`);
      const t = await r.text();
      yes(/name="words"\r\n\r\nनमस्ते\r\n/.test(t), "the words aren't in it");
      yes(/name="file"; filename="a\.png"\r\nContent-Type: image\/png\r\n\r\n/i.test(t), "the file isn't in it");
    }],
    ["bodies", "reading a body as a stream", async () => {
      const reader = new Response("one two").body.getReader();
      let all = "";
      for (;;) { const { value, done } = await reader.read(); if (done) break; all += dec.decode(value); }
      same(all, "one two");
      const s = new ReadableStream({ start(c) { c.enqueue(enc.encode("x")); c.close(); } });
      same(await new Response(s).text(), "x");
    }],
    // --- crypto ----------------------------------------------------------
    ["crypto", "getRandomValues and randomUUID", () => {
      const a = crypto.getRandomValues(new Uint8Array(32));
      yes(a.some((x) => x !== a[0]), "not random");
      yes(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(crypto.randomUUID()), "randomUUID");
    }],
    ["crypto", "SHA-1, SHA-256, SHA-384, SHA-512", async () => {
      const want = {
        "SHA-1": "e1a4ac7f9d9126b2cb01228196ce9c6dba34fc90",
        "SHA-256": "eb17ef1ec675ed3c31d6b4e1b316e539cf563d39e0dbdbad6353526bbc78bfbb",
        "SHA-384": "ac4042e685f2c75c2badfec78933146549022c1695d4a5f67acc3fc82705a2322baf497c5f067d56a61a126c29c217b5",
        "SHA-512": "a53e9498d42ccd9fcc2416df2c7e1fa5304e5c4ace85ae9cdc2077efbd42eea1e20f1716e8b83db68e0b7ef037048c1ea496fec8a8d7345ebf0107aa0f16cfd4",
      };
      for (const [k, v] of Object.entries(want)) same(hex(await sub().digest(k, DATA)), v, k);
    }],
    ["crypto", "AES-GCM, AES-CBC, AES-CTR", async () => {
      const key = (n) => sub().importKey("raw", KEY, n, false, ["encrypt", "decrypt"]);
      const gcm = { name: "AES-GCM", iv: IV, additionalData: enc.encode("aad") };
      const g = await sub().encrypt(gcm, await key("AES-GCM"), DATA);
      same(hex(g), "4d0bd235166eb8d42639bb6024ff143f19bc28fe685325f95b3c728c3cb762247cc6ff55f5075fb5238b", "AES-GCM");
      same(dec.decode(await sub().decrypt(gcm, await key("AES-GCM"), g)), "Batiyao नमस्ते", "AES-GCM back");
      const bad = new Uint8Array(g); bad[0] ^= 1;
      const e = await refused(async () => sub().decrypt(gcm, await key("AES-GCM"), bad), "a changed message");
      same(e.name, "OperationError", "a changed message's error");
      same(hex(await sub().encrypt({ name: "AES-CBC", iv: IV16 }, await key("AES-CBC"), DATA)), "7138cbf236a3d6276138d41b13c417d09cd0fd48f74910994b3f2a84141b6d18", "AES-CBC");
      same(hex(await sub().encrypt({ name: "AES-CTR", counter: IV16, length: 64 }, await key("AES-CTR"), DATA)), "b06f92262bc1d964806a5c761ad7eea4fc8d37dc123eb0fd8457", "AES-CTR");
    }],
    ["crypto", "HMAC, HKDF, PBKDF2", async () => {
      const h = await sub().importKey("raw", KEY, { name: "HMAC", hash: "SHA-256" }, false, ["sign", "verify"]);
      const mac = await sub().sign("HMAC", h, DATA);
      same(hex(mac), "5b8a486ab79903bcdb43791224a0794a9a1faeab9c1bc4a2a660d39b3013c0ce", "HMAC");
      yes(await sub().verify("HMAC", h, mac, DATA), "HMAC verify");
      const hk = await sub().importKey("raw", KEY, "HKDF", false, ["deriveBits"]);
      same(hex(await sub().deriveBits({ name: "HKDF", hash: "SHA-256", salt: IV, info: DATA }, hk, 256)), "7841145901dc9431bc17e1dc4ea3f63b0395adca82ab51e28a4677a2e3c760de", "HKDF");
      const pb = await sub().importKey("raw", KEY, "PBKDF2", false, ["deriveBits"]);
      same(hex(await sub().deriveBits({ name: "PBKDF2", hash: "SHA-256", salt: IV, iterations: 1000 }, pb, 256)), "78cc688ae170d15340d045551d109f2618f6f1e727348121d5c7fa4886cba2d7", "PBKDF2");
    }],
    ["crypto", "ECDH and ECDSA, P-256 and P-384", async () => {
      for (const namedCurve of ["P-256", "P-384"]) {
        const a = await sub().generateKey({ name: "ECDH", namedCurve }, true, ["deriveBits"]);
        const b = await sub().generateKey({ name: "ECDH", namedCurve }, true, ["deriveBits"]);
        const raw = await sub().exportKey("raw", b.publicKey);
        const bPub = await sub().importKey("raw", raw, { name: "ECDH", namedCurve }, true, []);
        const bits = namedCurve === "P-256" ? 256 : 384;
        same(
          hex(await sub().deriveBits({ name: "ECDH", public: bPub }, a.privateKey, bits)),
          hex(await sub().deriveBits({ name: "ECDH", public: a.publicKey }, b.privateKey, bits)), "ECDH " + namedCurve);
        const s = await sub().generateKey({ name: "ECDSA", namedCurve }, true, ["sign", "verify"]);
        const alg = { name: "ECDSA", hash: "SHA-256" };
        const sig = await sub().sign(alg, s.privateKey, DATA);
        same(sig.byteLength, bits / 4, "ECDSA signature length");
        const jwk = await sub().exportKey("jwk", s.publicKey);
        const pub = await sub().importKey("jwk", { kty: jwk.kty, crv: jwk.crv, x: jwk.x, y: jwk.y }, { name: "ECDSA", namedCurve }, true, ["verify"]);
        yes(await sub().verify(alg, pub, sig, DATA), "ECDSA verify " + namedCurve);
      }
    }],
    ["crypto", "RSA-OAEP, RSA-PSS, RSASSA-PKCS1-v1_5", async () => {
      const g = { modulusLength: 2048, publicExponent: new Uint8Array([1, 0, 1]), hash: "SHA-256" };
      const k = await sub().generateKey({ name: "RSASSA-PKCS1-v1_5", ...g }, true, ["sign", "verify"]);
      const spki = await sub().exportKey("spki", k.publicKey);
      const pkcs8 = await sub().exportKey("pkcs8", k.privateKey);
      const sig = await sub().sign("RSASSA-PKCS1-v1_5", k.privateKey, DATA);
      yes(await sub().verify("RSASSA-PKCS1-v1_5", k.publicKey, sig, DATA), "RSASSA-PKCS1-v1_5");
      const pss = { name: "RSA-PSS", saltLength: 32 };
      const pp = await sub().importKey("pkcs8", pkcs8, { name: "RSA-PSS", hash: "SHA-256" }, false, ["sign"]);
      const pu = await sub().importKey("spki", spki, { name: "RSA-PSS", hash: "SHA-256" }, false, ["verify"]);
      yes(await sub().verify(pss, pu, await sub().sign(pss, pp, DATA), DATA), "RSA-PSS");
      const op = await sub().importKey("pkcs8", pkcs8, { name: "RSA-OAEP", hash: "SHA-256" }, false, ["decrypt"]);
      const ou = await sub().importKey("spki", spki, { name: "RSA-OAEP", hash: "SHA-256" }, false, ["encrypt"]);
      same(dec.decode(await sub().decrypt("RSA-OAEP", op, await sub().encrypt("RSA-OAEP", ou, DATA))), "Batiyao नमस्ते", "RSA-OAEP");
    }],
    // --- WebAssembly -----------------------------------------------------
    ["wasm", "a .wasm file of its own, with live memory", async () => {
      const res = await fetch("dist/check.wasm");
      same([res.status, res.headers.get("content-type")], [200, "application/wasm"], "fetch of its own file");
      const bytes = await res.arrayBuffer();
      same(bytes.byteLength, 137, "its size");
      yes(WebAssembly.validate(bytes), "validate");
      let during;
      let x;
      const { instance } = await WebAssembly.instantiate(bytes, { env: { tick(p) {
        const m = new Uint8Array(x.memory.buffer);
        during = m[p];     // what the module just wrote, seen from inside its call
        m[p + 1] = 88;     // and written back while it still runs
      } } });
      x = instance.exports;
      same(x.add(2147483647, 1), -2147483648, "add");
      const view = new Uint8Array(x.memory.buffer);
      view[5] = 42;
      same(x.peek(5), 42, "what JavaScript wrote, read by the module");
      x.poke(9, 77);
      same([during, view[9], x.peek(10)], [77, 77, 88], "what the module wrote, read by JavaScript");
      same(x.grow(1), 1, "memory.grow");
      same([view.length, x.memory.buffer.byteLength, new Uint8Array(x.memory.buffer)[9]], [0, 131072, 77], "the memory after growing");
      const mod = new WebAssembly.Module(bytes);
      same(WebAssembly.Module.exports(mod).map((e) => e.name), ["add", "poke", "peek", "grow", "memory"]);
      let e; try { x.memory.grow(100); } catch (err) { e = err; }
      yes(e instanceof RangeError, "growing past its most didn't throw a RangeError");
    }],
    // The parts that wasm-bindgen and Emscripten modules lean on.
    ["wasm", "tables, globals, references, 64-bit numbers", async () => {
      const seen = [];
      const env = { env: { call(o, n) { seen.push(o); return typeof o === "function" ? o(n) : -1; } } };
      const { instance, module } = await WebAssembly.instantiateStreaming(fetch("dist/more.wasm"), env);
      const x = instance.exports;
      yes(module instanceof WebAssembly.Module && x.table instanceof WebAssembly.Table && x.stack instanceof WebAssembly.Global && x.memory instanceof WebAssembly.Memory, "what it exports");
      same([x.indirect(0, 21), x.table.get(0)(4), x.table.length], [42, 8, 2], "a call through the table");
      x.table.set(1, x.byte);
      same(x.indirect(1, 255), -1, "a table entry set from JavaScript");
      same([x.table.grow(1), x.table.length], [2, 3], "Table.grow");
      same(x.mul64(4294967296n, 3n), 12884901888n, "64-bit numbers as BigInt");
      x.stack.value -= 16;
      same([x.stack.value, new WebAssembly.Global({ value: "i32", mutable: true }, 7).value], [65520, 7], "a global");
      const thing = { any: "object" };
      x.keep(0, thing); same([x.use(0, 1), seen[0] === thing], [-1, true], "an object kept by the module");
      same(x.more(2), 1, "table.grow in the module");
      x.keep(2, (n) => (n > 0 ? x.use(2, n - 1) + 1 : 0));
      same(x.use(2, 20), 20, "JavaScript and the module calling each other, 20 deep");
      x.put(100);
      same(dec.decode(new Uint8Array(x.memory.buffer, 100, 16)), "BatiyaoBatiyao!!", "bulk memory");
      same([...x.both(1, 2)], [2, 1], "two results");
      same([x.whole(1e20), x.whole(NaN)], [2147483647, 0], "a number too big for an integer");
      let e; try { x.stop(); } catch (err) { e = err; }
      yes(e instanceof WebAssembly.RuntimeError, "unreachable isn't a WebAssembly.RuntimeError");
      const mod = await WebAssembly.compileStreaming(fetch("dist/more.wasm"));
      let l; try { await WebAssembly.instantiate(mod, {}); } catch (err) { l = err; }
      yes(l instanceof TypeError, "a missing import isn't a TypeError");
      let c; try { await WebAssembly.compile(new Uint8Array([0, 97, 115, 109, 9, 9, 9, 9])); } catch (err) { c = err; }
      yes(c instanceof WebAssembly.CompileError, "a broken module isn't a CompileError");
    }],
    ["wasm", "a listed file only", async () => {
      const r = await fetch("dist/not-listed.wasm");
      same(r.status, 404);
    }],
    // --- batiyao.plugin --------------------------------------------------
    ["plugin", "config, read-only", async () => {
      yes(batiyao.plugin.config && typeof batiyao.plugin.config === "object", "no config");
      same(batiyao.plugin.config.greeting ?? null, batiyao.plugin.config.greeting ? String(batiyao.plugin.config.greeting) : null);
      yes(Object.isFrozen(batiyao.plugin.config), "config isn't frozen");
    }],
    ["plugin", "storage", async () => {
      const s = batiyao.plugin.storage;
      await s.set("check", "नम");
      same(await s.get("check"), "नम");
      yes((await s.keys()).includes("check"), "keys");
      await refused(() => s.set("big", "x".repeat(70 * 1024)), "70 KB in a 64 KB store", /storage is full/);
      same(await s.get("big"), null, "after a refused set");
      await s.delete("check");
      same(await s.get("check"), null, "after delete");
    }],
    ["plugin", "files: the kinds and the refusals", async () => {
      const f = batiyao.plugin.files;
      yes(/^batiyao-file:/.test(await f.put(enc.encode("words"), { mimeType: "text/plain", name: "a.txt" })), "put gave no batiyao-file: address");
      await refused(() => f.put(enc.encode("words"), { mimeType: "image/png", name: "a.png" }), "words called a picture", /bytes are text\/plain, not image\/png/);
      await refused(() => f.put(enc.encode("x"), { mimeType: "application/zip" }), "a kind that isn't taken", /isn't a kind the app takes/);
      const w = await f.open({ mimeType: "text/plain", name: "b.txt" });
      await w.write(enc.encode("one ")); await w.write(new Blob(["two"])); w.abort();
      await refused(() => w.write(enc.encode("x")), "writing after abort", /already closed/);
    }],
    ["plugin", "sign-in asks for a declared one", async () => {
      await refused(() => batiyao.plugin.signedIn("nobody"), "an undeclared sign-in", /no sign-in "nobody" in the manifest/);
    }],
    // --- what isn't there ------------------------------------------------
    ["closed", "nothing else reaches out or keeps things", () => {
      const there = ["XMLHttpRequest", "indexedDB", "caches", "importScripts", "localStorage", "sessionStorage", "document", "window",
        "RTCPeerConnection", "WebTransport", "EventSource", "BroadcastChannel", "Worker", "SharedWorker", "require", "process", "Buffer"]
        .filter((k) => typeof globalThis[k] !== "undefined");
      same(there, [], "these exist");
    }],
    // --- the network, one real host --------------------------------------
    ["network", "a listed host, its headers and compression", async () => {
      const r = await fetch(HOST + "/api/rest_v1/page/summary/Taj_Mahal", { headers: { Accept: "application/json", "User-Agent": "Batiyao-plugin-self-check/1 (https://developer.batiyao.com)" } });
      same(r.status, 200);
      yes(/json/.test(r.headers.get("content-type") || ""), "its type");
      same((await r.json()).title, "Taj Mahal");
    }],
    ["network", "redirects: followed and by hand", async () => {
      const ua = { "User-Agent": "Batiyao-plugin-self-check/1 (https://developer.batiyao.com)" };
      const m = await fetch(HOST + "/wiki/taj_Mahal", { redirect: "manual", headers: ua });
      yes(m.status >= 301 && m.status <= 302, `by hand: the status was ${m.status}`);
      yes(/\/wiki\/Taj_Mahal$/.test(m.headers.get("location") || ""), "by hand: no Location");
      const f = await fetch(HOST + "/wiki/taj_Mahal", { headers: ua, method: "HEAD" });
      same([f.status, f.redirected, f.url], [200, true, HOST + "/wiki/Taj_Mahal"], "followed");
    }],
    ["network", "a host that isn't listed is refused", async () => {
      const e = await refused(() => fetch("https://example.com/"), "https://example.com", /not in allowed_hosts/);
      yes(e instanceof TypeError, "not a TypeError");
      await refused(() => fetch("http://en.wikipedia.org/"), "http://");
    }],
    ["network", "an aborted fetch", async () => {
      const c = new AbortController(); c.abort();
      same((await refused(() => fetch(HOST + "/", { signal: c.signal }), "an aborted fetch")).name, "AbortError");
    }],
    ["network", "WebSocket: the refusals and the constants", async () => {
      same([WebSocket.CONNECTING, WebSocket.OPEN, WebSocket.CLOSING, WebSocket.CLOSED], [0, 1, 2, 3]);
      same((await refused(() => new WebSocket("wss://example.com/"), "a host that isn't listed", /not in allowed_hosts/)).name, "SecurityError");
      same((await refused(() => new WebSocket("ws://en.wikipedia.org/"), "ws://")).name, "SyntaxError");
    }],
  ];

  async function selfCheck(args, progress) {
    const list = checks.filter(([g]) => g !== "network" || args.network !== false);
    const failed = [];
    let n = 0;
    for (const [group, name, run] of list) {
      try { await run(); } catch (e) { failed.push({ check: `${group}: ${name}`, why: String((e && e.message) || e).slice(0, 300) }); }
      progress(++n, list.length, name);
    }
    const passed = list.length - failed.length;
    const lines = [`Plugin self-check ${VERSION}: ${passed} of ${list.length} passed.`, ...failed.map((f) => `FAILED ${f.check}. ${f.why}`)];
    return { content: [{ type: "text", text: lines.join("\n") }], structuredContent: { version: VERSION, checks: list.length, passed, failed }, ...(failed.length ? { isError: true } : {}) };
  }

  // --- a tool that makes something: the same one everywhere ---------------
  const SIZES = { "1:1": [720, 720], "4:5": [720, 900], "9:16": [720, 1280], "16:9": [1280, 720] };
  const table = Array.from({ length: 256 }, (_, n) => { for (let k = 0; k < 8; k++) n = n & 1 ? 0xedb88320 ^ (n >>> 1) : n >>> 1; return n >>> 0; });
  const crc = (b) => { let c = 0xffffffff; for (const x of b) c = table[(c ^ x) & 255] ^ (c >>> 8); return (c ^ 0xffffffff) >>> 0; };
  const be = (n) => [n >>> 24, (n >>> 16) & 255, (n >>> 8) & 255, n & 255];
  const chunk = (type, body) => {
    const b = new Uint8Array(8 + body.length + 4);
    b.set(be(body.length)); b.set(enc.encode(type), 4); b.set(body, 8);
    b.set(be(crc(b.subarray(4, 8 + body.length))), 8 + body.length);
    return b;
  };
  // A flat colour (from the words and the seed) with a lighter frame, as an
  // indexed PNG in stored blocks: small, and the same bytes everywhere.
  async function draw(words, seed, [w, h]) {
    const c = new Uint8Array(await crypto.subtle.digest("SHA-256", enc.encode(`${seed}\n${words}`)));
    const row = w + 1;
    const raw = new Uint8Array(row * h);
    for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) if (x < 24 || y < 24 || x >= w - 24 || y >= h - 24) raw[y * row + 1 + x] = 1;
    const parts = [0x78, 0x01];
    const z = new Uint8Array(2 + raw.length + Math.ceil(raw.length / 65535) * 5 + 4);
    z.set(parts);
    let at = 2;
    for (let i = 0; i < raw.length; i += 65535) {
      const n = Math.min(65535, raw.length - i);
      z.set([i + n >= raw.length ? 1 : 0, n & 255, n >> 8, ~n & 255, (~n >> 8) & 255], at);
      z.set(raw.subarray(i, i + n), at + 5);
      at += 5 + n;
    }
    let a = 1, b = 0;
    for (const x of raw) { a = (a + x) % 65521; b = (b + a) % 65521; }
    z.set(be(((b << 16) | a) >>> 0), at);
    const all = [
      Uint8Array.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
      chunk("IHDR", Uint8Array.from([...be(w), ...be(h), 8, 3, 0, 0, 0])),
      chunk("PLTE", Uint8Array.from([c[0], c[1], c[2], ...[c[0], c[1], c[2]].map((v) => Math.min(255, v + 60))])),
      chunk("IDAT", z), chunk("IEND", new Uint8Array(0)),
    ];
    return new Blob(all, { type: "image/png" });
  }
  async function makePicture(args) {
    const words = typeof args.prompt === "string" ? args.prompt : "";
    if (!words) return no("Say what the picture is of.");
    const shape = args.aspect_ratio ?? "1:1";
    if (!SIZES[shape]) return no(`The shape is one of ${Object.keys(SIZES).join(", ")}.`);
    const uri = await batiyao.plugin.files.put(await draw(words, args.seed ?? 0, SIZES[shape]), { mimeType: "image/png", name: "self-check.png" });
    return {
      content: [{ type: "text", text: "A test picture: one colour, chosen by the words." }, { type: "resource_link", uri, mimeType: "image/png", name: "self-check.png" }],
      structuredContent: { image_id: `flat-${shape.replace(":", "x")}` },
    };
  }
  async function returnPicture(args) {
    if (typeof args.image !== "string" || !args.image) return no("Attach a picture.");
    let bytes;
    try { bytes = Uint8Array.from(atob(args.image.replace(/^data:[^,]*,/, "")), (c) => c.charCodeAt(0)); } catch { return no("The picture isn't base64."); }
    const mimeType = bytes[0] === 0x89 ? "image/png" : bytes[0] === 0xff ? "image/jpeg" : null;
    if (!mimeType) return no("Only a PNG or a JPEG picture.");
    const name = mimeType === "image/png" ? "same.png" : "same.jpg";
    const uri = await batiyao.plugin.files.put(bytes, { mimeType, name });
    return {
      content: [{ type: "text", text: `The same picture back: ${bytes.length} bytes, SHA-256 ${hex(await crypto.subtle.digest("SHA-256", bytes))}.` }, { type: "resource_link", uri, mimeType, name }],
      structuredContent: { image_id: "same" },
    };
  }
  const no = (message) => ({ isError: true, content: [{ type: "text", text: message }], structuredContent: { code: "INVALID_INPUT", message } });

  const tools = [
    {
      "name": "self_check",
      "description": "Check that this device or computer gives AI plugins everything the plugin page promises, and say what failed. Changes nothing.",
      "inputSchema": {
        "type": "object",
        "properties": {
          "network": {
            "type": "boolean",
            "description": "false leaves out the checks that reach Wikipedia (default true)"
          }
        }
      },
      "annotations": {
        "readOnlyHint": true,
        "destructiveHint": false
      }
    },
    {
      "name": "make_test_picture",
      "description": "Make a plain test picture: one colour, chosen by the words. Only for testing plugins.",
      "inputSchema": {
        "type": "object",
        "properties": {
          "prompt": {
            "type": "string",
            "minLength": 1,
            "maxLength": 2000,
            "description": "Any words; they choose the colour"
          },
          "aspect_ratio": {
            "type": "string",
            "enum": [
              "1:1",
              "4:5",
              "9:16",
              "16:9"
            ],
            "description": "The picture's shape (default 1:1)"
          },
          "seed": {
            "type": "integer",
            "minimum": 0,
            "maximum": 4294967295,
            "description": "Another number, another colour"
          }
        },
        "required": [
          "prompt"
        ]
      },
      "outputSchema": {
        "type": "object",
        "properties": {
          "image_id": {
            "type": "string",
            "description": "The picture's id"
          }
        }
      },
      "annotations": {
        "readOnlyHint": false,
        "destructiveHint": false
      },
      "_meta": {
        "batiyao/kind": "image.generate",
        "batiyao/model": "self-check-test",
        "batiyao/host": "remote"
      }
    },
    {
      "name": "return_picture",
      "description": "Give one attached picture back unchanged, with its size and SHA-256. Only for testing plugins.",
      "inputSchema": {
        "type": "object",
        "properties": {
          "image": {
            "type": "string",
            "contentEncoding": "base64",
            "description": "A JPEG or PNG picture, at most 8 MB."
          },
          "prompt": {
            "type": "string",
            "maxLength": 2000,
            "description": "Not used"
          }
        }
      },
      "outputSchema": {
        "type": "object",
        "properties": {
          "image_id": {
            "type": "string",
            "description": "The picture's id"
          }
        }
      },
      "annotations": {
        "readOnlyHint": true,
        "destructiveHint": false
      },
      "_meta": {
        "batiyao/kind": "image.edit",
        "batiyao/model": "self-check-test",
        "batiyao/host": "remote"
      }
    }
  ];

  batiyao.plugin.serve(async (message) => {
    const { id, method, params } = message;
    if (id === undefined) return null;
    const ok = (result) => ({ jsonrpc: "2.0", id, result });
    if (method === "initialize") return ok({ protocolVersion: params?.protocolVersion ?? "2025-06-18", capabilities: { tools: {} }, serverInfo: { name: "plugin-self-check", version: VERSION } });
    if (method === "ping") return ok({});
    if (method === "tools/list") return ok({ tools });
    if (method === "tools/call") {
      const args = params?.arguments ?? {};
      const token = params?._meta?.progressToken;
      const progress = (p, total, message) => {
        if (token !== undefined) batiyao.plugin.notify({ jsonrpc: "2.0", method: "notifications/progress", params: { progressToken: token, progress: p, total, message } });
      };
      if (params?.name === "self_check") return ok(await selfCheck(args, progress));
      if (params?.name === "make_test_picture") return ok(await makePicture(args));
      if (params?.name === "return_picture") return ok(await returnPicture(args));
      return { jsonrpc: "2.0", id, error: { code: -32602, message: `Unknown tool: ${params?.name}` } };
    }
    return { jsonrpc: "2.0", id, error: { code: -32601, message: `Method not found: ${method}` } };
  });
})();
