// Expressions whose answer in the sandbox must be the one a browser gives.
// testdata/web.json holds Node's answers (node testdata/web.js > testdata/web.json).
const cases = [
  // URL
  ...['https://Example.COM', 'https://example.com:443/a/../b/./c?x=1#h', 'http://user:p%40ss@host.com:8080/p', 'https://a.com/%7Efoo/ü?q=ü&r=a b#ü "',
    'wss://hatch.example.net/live', 'https:\\\\a.com\\b\\c', '  https://a.com/x\n y ', 'https://a.com/a%2e%2e/b', 'https://a.com/x/%2e%2e/b', 'https://a.com//x//y',
    'data:text/plain,hi there', 'mailto:a@b.c', 'https://1.2.3.4:99/', 'https://[2001:DB8::1]:443/', 'file:///a/b', 'https://a.com?x', 'https://a.com/#', 'https://a.com/?', 'https:a.com/x',
    'blob:x', 'custom://h/p?q#f', "https://a.com/?a='b'", 'https://a.com/{x}|y^z`', 'https://a.b.c.d.example.org./x', 'https://a.com:0443/', 'https://a.com:80/', 'http://a.com:80/',
    'https://', 'nope', '//x.com/a', '/a', 'https://a b.com', 'https://a.com:99999', 'https://a.com:x', 'https://exa%6dple.com/', 'https://a.com/a%zz', 'https://a<b.com', 'http://256.1.1.1/', 'https://[::1', '',
  ].map((u) => `(() => { try { const u = new URL(${JSON.stringify(u)}); return [u.href, u.origin, u.protocol, u.username, u.password, u.host, u.hostname, u.port, u.pathname, u.search, u.hash].join(' | '); } catch (e) { return e.name; } })()`),
  ...[['a', 'https://x.com/b/c'], ['../a', 'https://x.com/b/c/d'], ['/a', 'https://x.com/b/c?q'], ['?z', 'https://x.com/b/c?q#h'], ['#z', 'https://x.com/b/c?q#h'], ['', 'https://x.com/b/c?q#h'], ['//y.com/z', 'https://x.com/b'],
    ['https:z', 'https://x.com/b/c'], ['http:z', 'https://x.com/b/c'], ['./', 'https://x.com/b/c'], ['..', 'https://x.com/b/c/d'], ['a', 'data:x'], ['a', 'nope'], ['\\a', 'https://x.com/b'], ['a:b', 'https://x.com/'], ['..//..//a', 'https://x.com/b/c/d/e'],
  ].map(([u, b]) => `(() => { try { return new URL(${JSON.stringify(u)}, ${JSON.stringify(b)}).href; } catch (e) { return e.name; } })()`),
  `(() => { const u = new URL('https://a.com/p?x=1'); u.searchParams.append('y', 'a b&c'); u.searchParams.set('x', 'ü'); u.hash = 'z'; u.pathname = 'q r?s'; u.port = '8443'; u.host = 'B.com'; return u.href; })()`,
  `(() => { const u = new URL('https://a.com:99/p?x=1#h'); u.search = ''; u.hash = ''; u.port = ''; u.protocol = 'wss'; u.username = 'a:b'; u.password = 'c@d'; return u.href + ' ' + JSON.stringify(u) + String(u); })()`,
  `new URLSearchParams('?a=1&b=%20x+y&a=2&c&=z&%zz=%E2%82%AC').toString()`,
  `JSON.stringify([...new URLSearchParams({ q: "it's (ok)! ~*-._", 'ü': '€ +&=' })]) + new URLSearchParams({ q: "it's (ok)! ~*-._", 'ü': '€ +&=' })`,
  `(() => { const p = new URLSearchParams([['b', '2'], ['a', '1'], ['b', '3']]); p.sort(); const s = p + ''; p.set('b', 9); p.delete('a'); return [s, p, p.get('zz'), p.has('b'), p.size, p.getAll('b')].join(' '); })()`,
  // Text
  `[...new TextEncoder().encode('aé€😀\\u0000z')].join()`,
  `[...new TextEncoder().encode('x\\ud800y\\udc00\\ud83d')].join()`,
  `JSON.stringify(new TextEncoder().encodeInto('a€b😀', new Uint8Array(6)))`,
  `new TextDecoder().decode(new Uint8Array([0xef, 0xbb, 0xbf, 97, 0xe2, 0x82, 0xac, 0xf0, 0x9f, 0x98, 0x80]))`,
  `JSON.stringify(new TextDecoder().decode(new Uint8Array([97, 0xff, 98, 0xe2, 0x82, 99, 0xf0, 0x9f, 0x98, 0xc0, 0x80, 0xed, 0xa0, 0x80, 0xf4, 0x90, 0x80, 0x80, 0xe2])))`,
  `(() => { try { return new TextDecoder('utf-8', { fatal: true }).decode(new Uint8Array([0xff])); } catch (e) { return e.name; } })()`,
  `(() => { const d = new TextDecoder(); let s = ''; for (const b of new TextEncoder().encode('a€😀é')) s += d.decode(new Uint8Array([b]), { stream: true }); return s + d.decode(); })()`,
  `(() => { const d = new TextDecoder(); return JSON.stringify(d.decode(new Uint8Array([97, 0xe2, 0x82]), { stream: true }) + '|' + d.decode()); })()`,
  `new TextDecoder('utf-16le').decode(new Uint8Array([0xff, 0xfe, 97, 0, 0x3d, 0xd8, 0, 0xde]))`,
  `new TextDecoder('latin1').decode(new Uint8Array([0xe9, 0x41])) + new TextDecoder('latin1').encoding`,
  `new TextDecoder().decode(new DataView(new Uint8Array([1, 97, 98, 99, 1]).buffer, 1, 3))`,
  `btoa('hello') + atob('aGVsbG8=') + atob(' aGVs bG8 ')`,
  `(() => { try { atob('*'); } catch (e) { return e.name; } })()`,
  `Uint8Array.from(atob('AP8Q'), (c) => c.charCodeAt(0)).join() + '|' + Uint8Array.from('123').join() + '|' + Uint8Array.from('a😀b', (c, i) => c.length * 10 + i).join() + '|' + Uint8Array.from([1, 2], (x) => x * 2).join() + '|' + Uint8Array.from(new Set([5])).join() + Uint16Array.from('12', (c) => +c).join()`,
  // Headers, Request, Response, bodies
  `JSON.stringify([...new Headers([['B', '1'], ['a', ' 2 '], ['b', '3'], ['Set-Cookie', 'x=1'], ['set-cookie', 'y=2']])]) + new Headers({ A: 'z' }).get('a') + new Headers().get('q')`,
  `(() => { try { new Headers({ 'a b': '1' }); } catch (e) { return e.name; } })() + (() => { try { new Headers({ a: 'x\\ny' }); } catch (e) { return e.name; } })()`,
  `(async () => { const r = new Response('{"a":[1]}', { status: 201, statusText: 'Made', headers: { 'x-a': '1' } }); return [r.ok, r.status, r.statusText, r.headers.get('content-type'), JSON.stringify(await r.json()), r.bodyUsed, await r.text().catch((e) => e.name)].join(); })()`,
  `(async () => { const r = Response.json({ a: 1 }); const c = r.clone(); return [r.headers.get('content-type'), await r.text(), await c.text(), r.url === '', r.redirected].join(); })()`,
  `(async () => { let s = ''; const d = new TextDecoder(); for await (const c of new Response('streamed body').body) s += d.decode(c, { stream: true }); return s; })()`,
  `(async () => { const rd = new Response(new Uint8Array(3)).body.getReader(); const a = await rd.read(); const b = await rd.read(); return a.value.length + ',' + a.done + ',' + b.done; })()`,
  `(async () => { const b = new Blob(['ab', new Uint8Array([99]), new Blob(['d'])], { type: 'Text/Plain' }); const s = b.slice(1, 3, 'x/y'); return [b.size, b.type, await b.text(), await s.text(), s.type, (await b.arrayBuffer()).byteLength, await b.slice(-1).text()].join(); })()`,
  `(async () => { const f = new File(['x'], 'a.txt', { type: 'text/plain' }); return [f.name, f.size, f instanceof Blob, await new Response(f).text()].join(); })()`,
  `(() => { const r = new Request('https://a.com/x', { method: 'post', body: 'hi' }); return [r.method, r.url, r.headers.get('content-type')].join(); })()`,
  `(() => { try { new Request('https://a.com', { body: 'x' }); } catch (e) { return e.name; } })()`,
  `(async () => (await new Request('https://a.com', { method: 'POST', body: new URLSearchParams({ a: 'b c' }) }).text()))()`,
  `(async () => { const f = new FormData(); f.append('a', '1'); f.append('f', new Blob(['zz'], { type: 'text/plain' }), 'n"m.txt'); const r = new Request('https://a.com', { method: 'POST', body: f }); const edge = r.headers.get('content-type').split('boundary=')[1]; return JSON.stringify((await r.text()).replaceAll(edge, 'EDGE').trimEnd()); })()`,
  `(async () => { const f = await new Response(new URLSearchParams('a=1&b=2')).formData(); return f.get('a') + f.get('b') + f.has('c') + [...f.keys()]; })()`,
  `(async () => { const s = new ReadableStream({ start(c) { c.enqueue(1); c.enqueue(2); c.close(); } }); const out = []; for await (const x of s) out.push(x); return out.join(); })()`,
  `(async () => { let n = 0; const s = new ReadableStream({ async pull(c) { await null; if (n === 3) c.close(); else c.enqueue(n++); } }); const out = []; for await (const x of s) out.push(x); return out.join(); })()`,
  `(async () => { const s = new ReadableStream({ start(c) { c.error(new RangeError('no')); } }); try { await s.getReader().read(); } catch (e) { return e.name + e.message; } })()`,
  // Events, timers, abort
  `(async () => { const o = []; setTimeout(() => o.push('b'), 20); setTimeout((x) => o.push(x), 1, 'a'); const c = setTimeout(() => o.push('never'), 5); clearTimeout(c); queueMicrotask(() => o.push('m')); await new Promise((r) => setTimeout(r, 60)); return o.join(); })()`,
  `(async () => { let n = 0; await new Promise((r) => { const i = setInterval(() => { if (++n === 3) { clearInterval(i); r(); } }, 2); }); return n; })()`,
  `(() => { const c = new AbortController(); const o = []; c.signal.addEventListener('abort', (e) => o.push(e.type + c.signal.reason.name)); c.signal.onabort = () => o.push('on'); c.abort(); c.abort(); return o.sort().join() + c.signal.aborted; })()`,
  `(() => { try { AbortSignal.abort('why').throwIfAborted(); } catch (e) { return e; } })() + AbortSignal.any([AbortSignal.abort(7)]).reason`,
  `(async () => { const s = AbortSignal.timeout(3); await new Promise((r) => s.addEventListener('abort', r)); return s.reason.name; })()`,
  `(() => { const t = new EventTarget(); const o = []; const f = () => o.push(1); t.addEventListener('x', f); t.addEventListener('x', f); t.addEventListener('x', () => o.push(2), { once: true }); t.addEventListener('x', { handleEvent: () => o.push(3) }); t.dispatchEvent(new Event('x')); t.removeEventListener('x', f); t.dispatchEvent(new Event('x')); return o.join(); })()`,
  // structuredClone
  `(() => { const a = { d: new Date(5), m: new Map([[1, { x: new Set([2]) }]]), u: new Uint8Array([1, 2]), n: null, z: undefined, r: /a/gi, b: 10n }; a.self = a; const c = structuredClone(a); return [c !== a, c.self === c, c.d.getTime(), c.m.get(1).x.has(2), c.u.join(), 'z' in c, String(c.r), c.b].join(); })()`,
  `(() => { try { structuredClone(() => 1); } catch (e) { return e.name; } })()`,
  // crypto
  ...['SHA-1', 'SHA-256', 'SHA-384', 'SHA-512'].map((h) => `(async () => hex(await crypto.subtle.digest('${h}', new TextEncoder().encode('abc'))))()`),
  `(async () => { const k = await crypto.subtle.importKey('raw', new Uint8Array(20).fill(11), { name: 'HMAC', hash: 'SHA-256' }, false, ['sign', 'verify']); const s = await crypto.subtle.sign('HMAC', k, new TextEncoder().encode('Hi There')); return hex(s) + await crypto.subtle.verify('HMAC', k, s, new TextEncoder().encode('Hi There')) + await crypto.subtle.verify('HMAC', k, s, new TextEncoder().encode('Hi there')) + k.algorithm.name + k.algorithm.length + k.algorithm.hash.name + k.type; })()`,
  `(async () => { const k = await crypto.subtle.importKey('raw', new Uint8Array(32).fill(1), 'AES-GCM', true, ['encrypt', 'decrypt']); const a = { name: 'AES-GCM', iv: new Uint8Array(12).fill(2), additionalData: new Uint8Array([9]) }; const c = await crypto.subtle.encrypt(a, k, new TextEncoder().encode('secret')); const p = await crypto.subtle.decrypt(a, k, c); let bad; try { await crypto.subtle.decrypt({ ...a, iv: new Uint8Array(12) }, k, c); } catch (e) { bad = e.name; } return hex(c) + new TextDecoder().decode(p) + bad + JSON.stringify(await crypto.subtle.exportKey('jwk', k)).length; })()`,
  `(async () => { const k = await crypto.subtle.importKey('raw', new Uint8Array(16).fill(1), 'AES-GCM', false, ['encrypt']); return hex(await crypto.subtle.encrypt({ name: 'AES-GCM', iv: new Uint8Array(16).fill(3) }, k, new Uint8Array(0))) + await crypto.subtle.exportKey('raw', k).catch(() => 'refused') + await crypto.subtle.decrypt({ name: 'AES-GCM', iv: new Uint8Array(16) }, k, new Uint8Array(16)).catch((e) => e.name); })()`,
  `(async () => { const k = await crypto.subtle.importKey('raw', new TextEncoder().encode('pw'), 'PBKDF2', false, ['deriveBits', 'deriveKey']); const a = { name: 'PBKDF2', hash: 'SHA-256', salt: new Uint8Array([1, 2]), iterations: 1000 }; const d = await crypto.subtle.deriveKey(a, k, { name: 'AES-GCM', length: 256 }, true, ['encrypt']); return hex(await crypto.subtle.deriveBits(a, k, 256)) + hex(await crypto.subtle.exportKey('raw', d)); })()`,
  `(async () => { const k = await crypto.subtle.importKey('raw', new Uint8Array(22).fill(11), 'HKDF', false, ['deriveBits']); return hex(await crypto.subtle.deriveBits({ name: 'HKDF', hash: 'SHA-256', salt: new Uint8Array([0, 1, 2]), info: new Uint8Array([240, 241]) }, k, 336)); })()`,
  `(async () => { const k = await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, true, ['sign', 'verify']); const d = new Uint8Array([1, 2, 3]); const s = await crypto.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, k.privateKey, d); const raw = await crypto.subtle.exportKey('raw', k.publicKey); const p = await crypto.subtle.importKey('raw', raw, { name: 'ECDSA', namedCurve: 'P-256' }, true, ['verify']); return [s.byteLength, raw.byteLength, await crypto.subtle.verify({ name: 'ECDSA', hash: 'SHA-256' }, p, s, d), await crypto.subtle.verify({ name: 'ECDSA', hash: 'SHA-256' }, p, s, new Uint8Array(3)), k.privateKey.usages, k.publicKey.usages, k.privateKey.type].join(); })()`,
  ...['ECDH', 'X25519'].map((n) => `(async () => { const g = () => crypto.subtle.generateKey({ name: '${n}', namedCurve: 'P-256' }, true, ['deriveBits']); const a = await g(), b = await g(); const x = await crypto.subtle.deriveBits({ name: '${n}', public: b.publicKey }, a.privateKey, 256), y = await crypto.subtle.deriveBits({ name: '${n}', public: a.publicKey }, b.privateKey, 256); return (hex(x) === hex(y)) + ',' + x.byteLength; })()`),
  `(async () => { const j = { kty: 'EC', crv: 'P-256', x: 'f83OJ3D2xF1Bg8vub9tLe1gHMzV76e8Tus9uPHvRVEU', y: 'x_FEzRu9m36HLN_tue659LNpXW6pCyStikYjKIWI5a0', d: 'jpsQnnGQmL-YBIffH1136cspYG6-0iY7X1fCE9-E9LI', ext: true }; const k = await crypto.subtle.importKey('jwk', j, { name: 'ECDH', namedCurve: 'P-256' }, true, ['deriveBits']); const p = await crypto.subtle.importKey('jwk', { kty: j.kty, crv: j.crv, x: j.x, y: j.y }, { name: 'ECDH', namedCurve: 'P-256' }, true, []); const o = await crypto.subtle.exportKey('jwk', k); return hex(await crypto.subtle.deriveBits({ name: 'ECDH', public: p }, k, 256)) + o.d + o.x + o.crv + hex(await crypto.subtle.exportKey('spki', p)) + (await crypto.subtle.exportKey('pkcs8', k)).byteLength; })()`,
  `(async () => { const k = await crypto.subtle.importKey('jwk', { kty: 'OKP', crv: 'Ed25519', d: 'nWGxne_9WmC6hEr0kuwsxERJxWl7MmkZcDusAxyuf2A', x: '11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo' }, 'Ed25519', true, ['sign']); const s = await crypto.subtle.sign('Ed25519', k, new Uint8Array(0)); return hex(s) + hex(await crypto.subtle.exportKey('pkcs8', k)); })()`,
  `(() => { const a = crypto.getRandomValues(new Uint32Array(1000)); return [a.length, new Set(a).size > 990, /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(crypto.randomUUID())].join(); })()`,
  `(() => { try { crypto.getRandomValues(new Uint8Array(65537)); } catch (e) { return e.name; } })()`,
];
globalThis.hex = (b) => [...new Uint8Array(b)].map((x) => x.toString(16).padStart(2, '0')).join('');
if (typeof process !== 'undefined') {
  const awake = setInterval(() => {}, 1000); // AbortSignal.timeout doesn't keep Node running
  const out = [];
  for (const c of cases) out.push([c, String(await (0, eval)(c))]);
  clearInterval(awake);
  console.log(JSON.stringify(out, null, 1));
}
