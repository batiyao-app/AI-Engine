#!/usr/bin/env python3
"""Drives videomcp over stdio the way the docs say the engine does, and checks
every answer: MP4 length/size with ffprobe, opening/closing frames against the
input pictures (PSNR), and error codes for bad input.

usage: run.py <videomcp binary> <testdata dir> <output dir>
"""
import base64, json, os, re, subprocess, sys

BIN, TD, OUT = sys.argv[1], sys.argv[2], sys.argv[3]
os.makedirs(OUT, exist_ok=True)
TMP = os.path.join(OUT, "tmp")  # the server's TMPDIR, to check it keeps nothing
os.makedirs(TMP, exist_ok=True)


def pic(name, mime=None):
    path = os.path.join(TD, name)
    mime = mime or {"png": "image/png", "jpg": "image/jpeg", "webp": "image/webp"}[name.rsplit(".", 1)[1]]
    return {"data": base64.b64encode(open(path, "rb").read()).decode(), "mime_type": mime, "name": name}


LONG = ("A red kite climbs over a windy beach at sunset; children run along the waterline "
        "and gulls wheel overhead. ") * 20
LONG = LONG[:2000]
SPECIAL = "100% {pts} it's a test: one, two; [three] \\ back\\slash %{localtime} 'quoted' \"double\""
HINDI = "समुद्र तट पर सूर्यास्त के समय लाल पतंग उड़ती है"

ok_cases = [
    # id, label, tool, args, checks
    (10, "animate-first-5s", "animate", {"image": pic("pat.png"), "prompt": "slow zoom", "duration_s": 5},
     {"dur": 5, "first": "pat.png"}),
    (11, "animate-last-10s", "animate", {"image": pic("pat.png"), "prompt": "zoom out to it", "duration_s": 10, "frame": "last"},
     {"dur": 10, "last": "pat.png"}),
    (12, "animate-end-same-aspect-5s", "animate", {"image": pic("pat.png"), "end_image": pic("mand.png"), "prompt": "becomes a fractal", "duration_s": 5},
     {"dur": 5, "first": "pat.png", "last": "mand.png"}),
    (13, "animate-end-other-aspect-10s", "animate", {"image": pic("pat.png"), "end_image": pic("mand_portrait.png"), "prompt": "x", "duration_s": 10, "frame": "first", "seed": 42},
     {"dur": 10, "first": "pat.png", "last_letterboxed": "mand_portrait.png"}),
    (14, "animate-portrait-15s", "animate", {"image": pic("portrait.png"), "prompt": "x", "duration_s": 15},
     {"dur": 15, "first": "portrait.png"}),
    (15, "animate-webp-5s", "animate", {"image": pic("pat.webp"), "prompt": "x", "duration_s": 5},
     {"dur": 5, "first": "pat.webp"}),
    (16, "animate-jpeg-last-5s", "animate", {"image": pic("bars.jpg"), "prompt": "x", "duration_s": 5, "frame": "last"},
     {"dur": 5, "last": "bars.jpg"}),
    (17, "animate-transparent-png-5s", "animate", {"image": pic("transparent.png"), "prompt": "x", "duration_s": 5},
     {"dur": 5}),
    (18, "animate-red-5s", "animate", {"image": pic("red.png"), "prompt": "x", "duration_s": 5},
     {"dur": 5, "first": "red.png"}),
    (20, "generate-norefs-16x9-5s", "generate", {"prompt": "A red kite over a windy beach at sunset", "duration_s": 5, "aspect_ratio": "16:9"},
     {"dur": 5, "size": (1280, 720)}),
    (21, "generate-norefs-long-9x16-10s", "generate", {"prompt": LONG, "duration_s": 10, "aspect_ratio": "9:16", "seed": 7},
     {"dur": 10, "size": (720, 1280)}),
    (22, "generate-norefs-special-1x1-5s", "generate", {"prompt": SPECIAL, "duration_s": 5, "aspect_ratio": "1:1"},
     {"dur": 5, "size": (720, 720)}),
    (23, "generate-norefs-hindi-4x5-5s", "generate", {"prompt": HINDI, "duration_s": 5, "aspect_ratio": "4:5"},
     {"dur": 5, "size": (720, 900)}),
    (24, "generate-1ref-1x1-5s", "generate", {"prompt": "The kite from picture 1", "duration_s": 5, "aspect_ratio": "1:1", "reference_images": [pic("pat.png")]},
     {"dur": 5, "size": (720, 720), "refs": ["pat.png"]}),
    (25, "generate-2refs-4x5-15s", "generate", {"prompt": "picture 1 meets picture 2", "duration_s": 15, "aspect_ratio": "4:5", "reference_images": [pic("pat.png"), pic("portrait.png")]},
     {"dur": 15, "size": (720, 900), "refs": ["pat.png", "portrait.png"]}),
    (26, "generate-2refs-9x16-10s", "generate", {"prompt": "picture 1 and picture 2", "duration_s": 10, "aspect_ratio": "9:16", "seed": 123, "reference_images": [pic("mand.png"), pic("bars.jpg")]},
     {"dur": 10, "size": (720, 1280), "refs": ["mand.png", "bars.jpg"]}),
]

p1 = pic("pat.png")
corrupt = {"data": base64.b64encode(b"\x89PNG\r\n\x1a\n" + b"garbage" * 50).decode(), "mime_type": "image/png"}
err_cases = [
    (40, "generate-3refs", "generate", {"prompt": "x", "duration_s": 5, "aspect_ratio": "1:1", "reference_images": [p1, p1, p1]}, "UNSUPPORTED"),
    (41, "generate-5refs", "generate", {"prompt": "x", "duration_s": 5, "aspect_ratio": "1:1", "reference_images": [p1] * 5}, "INVALID_INPUT"),
    (42, "generate-0refs", "generate", {"prompt": "x", "duration_s": 5, "aspect_ratio": "1:1", "reference_images": []}, "INVALID_INPUT"),
    (43, "generate-bad-aspect", "generate", {"prompt": "x", "duration_s": 5, "aspect_ratio": "4:3"}, "INVALID_INPUT"),
    (44, "animate-duration-7", "animate", {"image": p1, "prompt": "x", "duration_s": 7}, "INVALID_INPUT"),
    (45, "animate-end-and-last", "animate", {"image": p1, "end_image": p1, "prompt": "x", "duration_s": 5, "frame": "last"}, "INVALID_INPUT"),
    (46, "animate-no-prompt", "animate", {"image": p1, "duration_s": 5}, "INVALID_INPUT"),
    (47, "animate-empty-prompt", "animate", {"image": p1, "prompt": "", "duration_s": 5}, "INVALID_INPUT"),
    (48, "animate-unknown-input", "animate", {"image": p1, "prompt": "x", "duration_s": 5, "style": "anime"}, "INVALID_INPUT"),
    (49, "animate-bad-base64", "animate", {"image": {"data": "***not base64***", "mime_type": "image/png"}, "prompt": "x", "duration_s": 5}, "INVALID_INPUT"),
    (50, "animate-not-a-picture", "animate", {"image": {"data": base64.b64encode(b"hello world").decode(), "mime_type": "image/png"}, "prompt": "x", "duration_s": 5}, "INVALID_INPUT"),
    (51, "animate-gif-mime", "animate", {"image": {**p1, "mime_type": "image/gif"}, "prompt": "x", "duration_s": 5}, "INVALID_INPUT"),
    (52, "animate-seed-too-big", "animate", {"image": p1, "prompt": "x", "duration_s": 5, "seed": 4294967296}, "INVALID_INPUT"),
    (53, "animate-corrupt-png", "animate", {"image": corrupt, "prompt": "x", "duration_s": 5}, "INVALID_INPUT"),
    (54, "animate-duration-string", "animate", {"image": p1, "prompt": "x", "duration_s": "5"}, "INVALID_INPUT"),
    (55, "no-such-tool", "upscale", {"prompt": "x"}, "UNSUPPORTED"),
    (56, "animate-prompt-2001", "animate", {"image": p1, "prompt": "a" * 2001, "duration_s": 5}, "INVALID_INPUT"),
    (57, "animate-no-image", "animate", {"prompt": "x", "duration_s": 5}, "INVALID_INPUT"),
]


def run_server(lines, env_extra=None):
    env = dict(os.environ, TMPDIR=TMP, **(env_extra or {}))
    p = subprocess.run([BIN], input="".join(json.dumps(l) + "\n" for l in lines), capture_output=True, text=True, env=env)
    out = {}
    for line in p.stdout.splitlines():
        m = json.loads(line)
        out[m.get("id")] = m
    return out, p.stderr, p.returncode


def ffprobe(path):
    j = json.loads(subprocess.run(["ffprobe", "-v", "error", "-count_frames", "-show_format", "-show_streams", "-of", "json", path],
                                  capture_output=True, text=True).stdout)
    s = [x for x in j["streams"] if x["codec_type"] == "video"][0]
    return {"duration": float(j["format"]["duration"]), "codec": s["codec_name"], "profile": s.get("profile"),
            "w": s["width"], "h": s["height"], "frames": int(s["nb_read_frames"]), "fps": s["r_frame_rate"],
            "pix_fmt": s["pix_fmt"], "colorspace": s.get("color_space"), "audio": any(x["codec_type"] == "audio" for x in j["streams"])}


def ff(*a):
    return subprocess.run(["ffmpeg", "-hide_banner", "-y", "-nostdin", *a], capture_output=True, text=True)


def psnr(a, b):
    r = ff("-i", a, "-i", b, "-lavfi", "[0:v]format=rgb24[x];[1:v]format=rgb24[y];[x][y]psnr", "-f", "null", "-")
    m = re.search(r"average:([0-9.]+|inf)", r.stderr)
    return float(m.group(1)) if m else None


def frame(mp4, n, out):
    ff("-i", mp4, "-vf", f"select=eq(n\\,{n})", "-frames:v", "1", "-update", "1", out)
    return out


def reference(name, w, h, out, letterbox=False, colour="black"):
    vf = f"scale={w}:{h}:flags=lanczos"
    if letterbox:
        vf = f"scale={w}:{h}:force_original_aspect_ratio=decrease:flags=lanczos,pad={w}:{h}:(ow-iw)/2:(oh-ih)/2:color={colour}"
    ff("-i", os.path.join(TD, name), "-vf", vf + ",format=rgb24", "-frames:v", "1", out)
    return out


requests = [
    {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "test", "version": "0"}}},
    {"jsonrpc": "2.0", "method": "notifications/initialized"},
    {"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": {}},
    {"jsonrpc": "2.0", "id": 3, "method": "resources/list", "params": {}},
]
for cid, label, tool, a, _ in ok_cases + err_cases:
    requests.append({"jsonrpc": "2.0", "id": cid, "method": "tools/call", "params": {"name": tool, "arguments": a}})

resp, stderr, code = run_server(requests)
print("exit", code, "stderr:", stderr.strip() or "(none)")
print("initialize:", json.dumps(resp[1]["result"]))
tools = resp[2]["result"]["tools"]
for t in tools:
    sch = t["inputSchema"]
    refs = sch["properties"].get("reference_images", {})
    print(f"tool {t['name']}: _meta={t['_meta']} props={sorted(sch['properties'])} reference_images.maxItems={refs.get('maxItems')}")
print("resources/list ->", resp[3].get("error"))

# The embedded schemas must equal the published ones except the maxItems cap.
def doc_schema(md):
    text = open(md).read()
    return json.loads(text.split("```json\n", 1)[1].split("\n```", 1)[0])
docs = os.environ.get("DOCS")
if docs:
    a = doc_schema(os.path.join(docs, "video.animate.md"))
    g = doc_schema(os.path.join(docs, "video.generate.md"))
    g["properties"]["reference_images"]["maxItems"] = 2
    byname = {t["name"]: t["inputSchema"] for t in tools}
    print("animate schema == published:", byname["animate"] == a)
    print("generate schema == published (maxItems 2):", byname["generate"] == g)

failures = 0
print("\n== successes ==")
for cid, label, tool, a, chk in ok_cases:
    r = resp.get(cid)
    if not r or "result" not in r or r["result"].get("isError"):
        failures += 1
        print(f"FAIL {cid} {label}: {json.dumps(r)[:300] if r else 'no answer'}")
        continue
    res = r["result"]
    c = res["content"]
    assert len(c) == 1 and c[0]["type"] == "resource" and c[0]["resource"]["mimeType"] == "video/mp4" and c[0]["resource"]["uri"] == "batiyao:result/1", c
    blob = base64.b64decode(c[0]["resource"]["blob"])
    mp4 = os.path.join(OUT, f"{cid}-{label}.mp4")
    open(mp4, "wb").write(blob)
    info = ffprobe(mp4)
    notes = []
    if abs(info["duration"] - chk["dur"]) > 0.05 or info["frames"] != chk["dur"] * 24:
        failures += 1
        notes.append("WRONG LENGTH")
    if "size" in chk and (info["w"], info["h"]) != chk["size"]:
        failures += 1
        notes.append("WRONG SIZE")
    W, H, N = info["w"], info["h"], info["frames"]
    if "first" in chk:
        notes.append("first-frame PSNR vs image %.1f dB" % psnr(frame(mp4, 0, mp4 + ".f0.png"), reference(chk["first"], W, H, mp4 + ".ref0.png")))
    if "last" in chk:
        notes.append("last-frame PSNR vs picture %.1f dB" % psnr(frame(mp4, N - 1, mp4 + ".fN.png"), reference(chk["last"], W, H, mp4 + ".refN.png")))
    if "last_letterboxed" in chk:
        notes.append("last-frame PSNR vs letterboxed end_image %.1f dB" % psnr(frame(mp4, N - 1, mp4 + ".fN.png"), reference(chk["last_letterboxed"], W, H, mp4 + ".refN.png", letterbox=True)))
    if "refs" in chk:
        f0 = frame(mp4, 0, mp4 + ".f0.png")
        for i, name in enumerate(chk["refs"]):
            # Compare the opening frame with the reference fitted to the frame (best case for a match).
            notes.append("opening frame vs ref%d PSNR %.1f dB" % (i + 1, psnr(f0, reference(name, W, H, mp4 + f".ref{i}.png", letterbox=True))))
        for k, at in (("a", N * 2 // 5), ("b", N * 9 // 10)):
            frame(mp4, at, mp4 + f".mid{k}.png")
        notes.append("frames %d and %d saved" % (N * 2 // 5, N * 9 // 10))
    if not "refs" in chk and tool == "generate":
        frame(mp4, 0, mp4 + ".f0.png")
    print(f"ok   {cid} {label}: {len(blob)/1024:.0f} KiB, {info['duration']:.3f}s, {info['frames']} frames @ {info['fps']}, "
          f"{W}x{H} {info['codec']} {info['profile']} {info['pix_fmt']} {info['colorspace']} audio={info['audio']}; "
          f"_meta={json.dumps(res.get('_meta'))}; " + "; ".join(notes))

print("\n== errors ==")
for cid, label, tool, a, want in err_cases:
    r = resp.get(cid)
    res = (r or {}).get("result", {})
    got = res.get("structuredContent", {}).get("code")
    good = res.get("isError") is True and got == want and res["content"][0]["type"] == "text"
    failures += 0 if good else 1
    print(f"{'ok  ' if good else 'FAIL'} {cid} {label}: {got} — {res.get('structuredContent', {}).get('message')}")

left = os.listdir(TMP)
print("\ntemp folders left behind:", left or "none")
print("failures:", failures)
