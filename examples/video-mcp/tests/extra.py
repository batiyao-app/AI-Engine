#!/usr/bin/env python3
"""Extra checks: cancellation, SIGTERM mid-call, the colour-card fallback,
a missing ffmpeg, odd picture shapes, and how long calls take.

usage: extra.py <videomcp binary> <testdata dir> <output dir>
"""
import base64, json, os, signal, subprocess, sys, time

BIN, TD, OUT = sys.argv[1], sys.argv[2], sys.argv[3]
TMP = os.path.join(OUT, "tmp-extra")
os.makedirs(TMP, exist_ok=True)
F = ["ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-nostdin"]


def pic(path, mime="image/png"):
    return {"data": base64.b64encode(open(path, "rb").read()).decode(), "mime_type": mime}


def msg(i, method, params=None):
    m = {"jsonrpc": "2.0", "method": method}
    if i is not None:
        m["id"] = i
    if params is not None:
        m["params"] = params
    return json.dumps(m) + "\n"


def call(i, tool, a):
    return msg(i, "tools/call", {"name": tool, "arguments": a})


INIT = msg(1, "initialize", {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "t", "version": "0"}}) + msg(None, "notifications/initialized")
pat = pic(os.path.join(TD, "pat.png"))


def spawn(env_extra=None):
    env = dict(os.environ, TMPDIR=TMP, **(env_extra or {}))
    return subprocess.Popen([BIN], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, env=env)


def answers(text):
    return {json.loads(l).get("id"): json.loads(l) for l in text.splitlines() if l.strip()}


# 1. notifications/cancelled while the call runs: no answer, nothing left.
p = spawn()
p.stdin.write(INIT + call(7, "animate", {"image": pat, "prompt": "x", "duration_s": 15}))
p.stdin.flush()
time.sleep(0.8)
busy = os.listdir(TMP)
p.stdin.write(msg(None, "notifications/cancelled", {"requestId": 7, "reason": "person cancelled"}) + msg(8, "ping", {}))
out, err = p.communicate(timeout=120)
a = answers(out)
print("1 cancel: temp folders while running:", busy, "| answer to 7:", 7 in a, "| ping answered:", a.get(8, {}).get("result"),
      "| left behind:", os.listdir(TMP) or "none")

# 2. SIGTERM mid-call: ffmpeg stops, the temp folder goes, the server exits.
p = spawn()
p.stdin.write(INIT + call(9, "generate", {"prompt": "x", "duration_s": 15, "aspect_ratio": "16:9",
                                          "reference_images": [pat, pic(os.path.join(TD, "mand.png"))]}))
p.stdin.flush()
time.sleep(1.0)
busy = os.listdir(TMP)
p.send_signal(signal.SIGTERM)
t0 = time.time()
out, err = p.communicate(timeout=60)
print("2 SIGTERM: temp folders while running:", busy, "| exit", p.returncode, "in %.2fs" % (time.time() - t0),
      "| answer to 9:", 9 in answers(out), "| left behind:", os.listdir(TMP) or "none")

# 3. A font file that does not exist: this ffmpeg (built with fontconfig) quietly picks a system font instead.
#    (The plain-colour fallback is tested with tests/ffmpeg-notext.sh.)
p = spawn({"VIDEOMCP_FONT": "/nonexistent/font.ttf"})
out, err = p.communicate(INIT + call(10, "generate", {"prompt": "a kite", "duration_s": 5, "aspect_ratio": "16:9"}), timeout=120)
r = answers(out)[10]["result"]
ok = not r.get("isError")
if ok:
    path = os.path.join(OUT, "x3-missing-font.mp4")
    open(path, "wb").write(base64.b64decode(r["content"][0]["resource"]["blob"]))
    subprocess.run(F + ["-i", path, "-frames:v", "1", path + ".f0.png"])
    dur = subprocess.run(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", path], capture_output=True, text=True).stdout.strip()
    print("3 missing font file: answered with a video,", dur, "s (first frame saved to", path + ".f0.png)")
else:
    print("3 no font: ERROR", r)

# 4. ffmpeg missing: the server says so and exits before any MCP.
p = spawn({"FFMPEG": "/nonexistent/ffmpeg"})
out, err = p.communicate(INIT, timeout=30)
print("4 no ffmpeg: exit", p.returncode, "| stderr:", err.strip(), "| stdout:", out.strip() or "(none)")

# 5. Odd shapes: a 1x1 picture, a 4000x100 strip, a 100x4000 strip, a 20000x10 strip (too thin), a 17000x200 (too large).
shapes = {"one-pixel": "color=white:s=16x16,format=rgb24,scale=1:1", "wide-strip": "testsrc2=s=4000x100", "tall-strip": "testsrc2=s=100x4000",
          "too-thin": "color=blue:s=8000x16,format=rgb24,scale=8000:10", "too-large": "color=blue:s=17000x200"}
lines = INIT
for n, (name, src) in enumerate(shapes.items()):
    path = os.path.join(OUT, f"shape-{name}.png")
    subprocess.run(F + ["-f", "lavfi", "-i", src, "-frames:v", "1", path], check=True)
    lines += call(20 + n, "animate", {"image": pic(path), "prompt": "x", "duration_s": 5})
p = spawn()
out, err = p.communicate(lines, timeout=300)
a = answers(out)
for n, name in enumerate(shapes):
    r = a[20 + n]["result"]
    if r.get("isError"):
        print(f"5 {name}: {r['structuredContent']['code']} — {r['structuredContent']['message']}")
    else:
        path = os.path.join(OUT, f"x5-{name}.mp4")
        open(path, "wb").write(base64.b64decode(r["content"][0]["resource"]["blob"]))
        wh = subprocess.run(["ffprobe", "-v", "error", "-show_entries", "stream=width,height", "-of", "csv=s=x:p=0", path], capture_output=True, text=True).stdout.strip()
        print(f"5 {name}: video {wh}")

# 6. Timing of the longest calls, one at a time (the server runs one render at a time anyway).
big = os.path.join(OUT, "big-6000x4000.jpg")
subprocess.run(F + ["-f", "lavfi", "-i", "mandelbrot=s=6000x4000", "-frames:v", "1", "-q:v", "2", big], check=True)
for label, tool, a in [
    ("animate 15s 640x480", "animate", {"image": pat, "prompt": "x", "duration_s": 15}),
    ("animate 15s from a 6000x4000 JPEG", "animate", {"image": pic(big, "image/jpeg"), "prompt": "x", "duration_s": 15}),
    ("animate 15s end_image", "animate", {"image": pat, "end_image": pic(os.path.join(TD, "mand.png")), "prompt": "x", "duration_s": 15}),
    ("generate 15s 16:9 two refs", "generate", {"prompt": "x", "duration_s": 15, "aspect_ratio": "16:9", "reference_images": [pat, pic(big, "image/jpeg")]}),
]:
    t0 = time.time()
    p = spawn()
    out, err = p.communicate(INIT + call(30, tool, a), timeout=600)
    r = answers(out)[30]["result"]
    size = len(base64.b64decode(r["content"][0]["resource"]["blob"])) if not r.get("isError") else None
    print(f"6 {label}: {time.time() - t0:.1f}s, " + (f"{size/1024:.0f} KiB" if size else json.dumps(r)[:200]))
print("left behind:", os.listdir(TMP) or "none")
