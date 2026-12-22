#!/usr/bin/env python3
"""End-to-end tests for templatemcp over stdio (Python 3 standard library only).

    python3 tests/mcp_test.py [--server ./templatemcp] [--frames OUTDIR]

Starts the server once (as the engine does for a local stdio server), then:
- checks initialize and tools/list (the card, inputSchema == the card's slots),
- calls every combination of the three optional slots (8 calls) and some
  variants (JPEG and WebP photos, Hindi, long words, tricky characters),
- checks each video with ffprobe: 720x1280, H.264, yuv420p, at most the card's
  max_seconds,
- checks the documented error codes for bad input,
- cancels a call (notifications/cancelled) and checks it gets no answer,
- checks every per-call temporary folder is gone and that the server's log
  never holds the person's words.
With --frames, a frame of each video is saved there to look at.
"""
import argparse
import base64
import json
import os
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import queue

HERE = os.path.dirname(os.path.abspath(__file__))

FAILS = []


def check(cond, what):
    print(("  ok   " if cond else "  FAIL ") + what)
    if not cond:
        FAILS.append(what)


class Server:
    def __init__(self, path, workdir, logpath):
        self.log = open(logpath, "wb")
        self.p = subprocess.Popen([path, "-workdir", workdir], stdin=subprocess.PIPE,
                                  stdout=subprocess.PIPE, stderr=self.log)
        self.q = queue.Queue()
        self.next_id = 100
        threading.Thread(target=self._read, daemon=True).start()

    def _read(self):
        for line in self.p.stdout:
            self.q.put(json.loads(line))

    def send(self, msg):
        self.p.stdin.write((json.dumps(msg, ensure_ascii=False) + "\n").encode())
        self.p.stdin.flush()

    def request(self, method, params=None, timeout=120):
        self.next_id += 1
        rid = self.next_id
        m = {"jsonrpc": "2.0", "id": rid, "method": method}
        if params is not None:
            m["params"] = params
        self.send(m)
        return self.wait(rid, timeout)

    def wait(self, rid, timeout=120):
        end = time.time() + timeout
        while time.time() < end:
            try:
                m = self.q.get(timeout=max(0.1, end - time.time()))
            except queue.Empty:
                break
            if m.get("id") == rid:
                return m
        return None

    def call(self, args, timeout=120):
        return self.request("tools/call", {"name": "reference_greeting", "arguments": args}, timeout)

    def close(self):
        self.p.stdin.close()
        self.p.wait(timeout=60)
        self.log.close()


def ffmpeg(*args):
    subprocess.run(["ffmpeg", "-hide_banner", "-loglevel", "error", "-y", *args], check=True)


def make_photos(d):
    png = os.path.join(d, "p.png")
    ffmpeg("-f", "lavfi", "-i", "testsrc2=s=640x800:d=1", "-frames:v", "1", png)
    jpg = os.path.join(d, "p.jpg")
    ffmpeg("-f", "lavfi", "-i", "smptehdbars=s=1200x900:d=1", "-frames:v", "1", jpg)
    webp = os.path.join(d, "p.webp")
    ffmpeg("-f", "lavfi", "-i", "mandelbrot=s=500x500:end_pts=1", "-frames:v", "1", webp)
    out = {}
    for k, path, mime in (("png", png, "image/png"), ("jpg", jpg, "image/jpeg"), ("webp", webp, "image/webp")):
        with open(path, "rb") as f:
            out[k] = {"data": base64.b64encode(f.read()).decode(), "mime_type": mime, "name": os.path.basename(path)}
    return out


def probe_video(blob, d, label, frames_dir):
    path = os.path.join(d, label + ".mp4")
    with open(path, "wb") as f:
        f.write(base64.b64decode(blob))
    r = subprocess.run(["ffprobe", "-v", "error", "-show_entries",
                        "stream=codec_type,codec_name,width,height,pix_fmt,r_frame_rate:format=duration,format_name",
                        "-of", "json", path], capture_output=True, text=True, check=True)
    info = json.loads(r.stdout)
    if frames_dir:
        ffmpeg("-ss", "3.5", "-i", path, "-frames:v", "1", "-update", "1", os.path.join(frames_dir, label + ".png"))
    os.remove(path)
    return info


def check_video(resp, d, label, frames_dir, max_seconds):
    r = (resp or {}).get("result") or {}
    if r.get("isError") or not r.get("content"):
        check(False, "%s: a video (got %s)" % (label, json.dumps(r.get("structuredContent") or resp, ensure_ascii=False)[:200]))
        return
    c = r["content"]
    ok = len(c) == 1 and c[0].get("type") == "resource" and c[0]["resource"].get("mimeType") == "video/mp4"
    check(ok, "%s: one resource item, video/mp4" % label)
    if not ok:
        return
    info = probe_video(c[0]["resource"]["blob"], d, label, frames_dir)
    v = [s for s in info["streams"] if s["codec_type"] == "video"]
    a = [s for s in info["streams"] if s["codec_type"] == "audio"]
    dur = float(info["format"]["duration"])
    good = (len(v) == 1 and v[0]["codec_name"] == "h264" and v[0]["width"] == 720 and v[0]["height"] == 1280
            and v[0]["pix_fmt"] == "yuv420p" and 0 < dur <= max_seconds and not a)
    check(good, "%s: %sx%s %s %s %.2fs, %d audio streams, %d KB" % (
        label, v[0]["width"], v[0]["height"], v[0]["codec_name"], v[0]["pix_fmt"], dur, len(a),
        len(c[0]["resource"]["blob"]) * 3 // 4 // 1024))


def check_error(resp, code, label):
    r = (resp or {}).get("result") or {}
    sc = r.get("structuredContent") or {}
    check(r.get("isError") is True and sc.get("code") == code and sc.get("message")
          and r.get("content") and r["content"][0].get("type") == "text",
          "%s: %s (%s)" % (label, code, sc.get("code")))


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--server", default=os.path.join(HERE, "..", "templatemcp"))
    ap.add_argument("--frames", default="")
    a = ap.parse_args()
    if a.frames:
        os.makedirs(a.frames, exist_ok=True)

    tmp = tempfile.mkdtemp(prefix="tplref-test-")
    work = os.path.join(tmp, "work")
    os.makedirs(work)
    logpath = os.path.join(tmp, "server.log")
    photos = make_photos(tmp)
    s = Server(os.path.abspath(a.server), work, logpath)
    try:
        print("protocol")
        r = s.request("initialize", {"protocolVersion": "2025-06-18", "capabilities": {},
                                     "clientInfo": {"name": "mcp_test", "version": "1"}})
        check(r and r["result"]["protocolVersion"] == "2025-06-18" and "tools" in r["result"]["capabilities"],
              "initialize answers 2025-06-18 with tools")
        s.send({"jsonrpc": "2.0", "method": "notifications/initialized"})
        r = s.request("ping")
        check(r and r.get("result") == {}, "ping")
        r = s.request("prompts/list")
        check(r and r.get("error", {}).get("code") == -32601, "unknown method is -32601")
        r = s.request("tools/call", {"name": "nope", "arguments": {}})
        check(r and r.get("error", {}).get("code") == -32602, "unknown tool is -32602")
        r = s.request("initialize", {"protocolVersion": "2025-06-18", "capabilities": {},
                                     "clientInfo": {"name": "again", "version": "1"}})
        check(r and "result" in r, "initialize again on the same process (as the engine does)")

        r = s.request("tools/list")
        tools = r["result"]["tools"]
        check(len(tools) == 1, "one tool")
        t = tools[0]
        meta = t["_meta"]
        card = meta["batiyao/template"]
        check(meta["batiyao/kind"] == "template", "batiyao/kind template")
        check(meta["batiyao/model"] == card["id"] == "tpl_reference_greeting", "batiyao/model is the card's id")
        check(t["inputSchema"] == card["slots"], "inputSchema is the card's slots")
        check(card["author"]["type"] == "engine" and not any(k in card for k in ("steps", "fee_millis", "audience")),
              "author engine; no steps, fee or audience")
        check(card["layout"] == {"format": "batiyao-layout/1", "file": "layout.json"}
              and [p["file"] for p in card["package"]] == ["layout.json", "background.jpg"], "a layout the phone draws, with its package")
        check(card["output"] == {"mime_types": ["video/mp4"], "width": 720, "height": 1280, "max_seconds": 6}, "output 720x1280 mp4, max 6 s")
        check(card["cover"]["bytes"] <= 102400 and card["preview"]["bytes"] <= 409600
              and "url" not in card["cover"] and "url" not in card["preview"], "cover and preview within limits, as files")
        import hashlib
        for plate in [card["cover"], card["preview"]] + card["package"]:
            uri = "batiyao-file://reference_greeting/" + plate["file"]
            rr = s.request("resources/read", {"uri": uri})
            blob = base64.b64decode(rr["result"]["contents"][0]["blob"])
            check(len(blob) == plate["bytes"] and hashlib.sha256(blob).hexdigest() == plate["sha256"],
                  "resources/read serves " + plate["file"] + " as the card says")
        rr = s.request("resources/read", {"uri": "batiyao-file://reference_greeting/nothing.jpg"})
        check("error" in rr, "an unnamed file isn't served")
        check(not card["slots"].get("required"), "no slot is required")
        greet_default = card["slots"]["properties"]["greeting"]["x-batiyao-slot"]["default"]
        check(set(greet_default) >= {"en", "hi"}, "greeting default in en and hi")
        max_s = card["output"]["max_seconds"]

        print("every combination of optional slots")
        for photo in (False, True):
            for name in (False, True):
                for greeting in (False, True):
                    args = {}
                    if photo:
                        args["photo"] = photos["png"]
                    if name:
                        args["name"] = "Asha"
                    if greeting:
                        args["greeting"] = greet_default["hi"]
                    label = "combo-" + ("P" if photo else "-") + ("N" if name else "-") + ("G" if greeting else "-")
                    check_video(s.call(args), tmp, label, a.frames, max_s)

        print("variants")
        variants = {
            "jpeg-photo-en": {"photo": photos["jpg"], "name": "Ravi", "greeting": greet_default["en"]},
            "webp-photo-hindi-name": {"photo": photos["webp"], "name": "आशा", "greeting": "जन्मदिन मुबारक!"},
            "long-hindi": {"photo": photos["png"], "name": "श्रीमती अनुराधा कृष्णमूर्ति-वेंकटरमन",
                           "greeting": "दीपावली की हार्दिक शुभकामनाएँ! आपके घर में सुख, समृद्धि और शांति का वास हो। माँ लक्ष्मी की कृपा सदा बनी रहे, यही प्रार्थना है।"},
            "one-long-word": {"name": "Supercalifragilisticexpialidociousxxxxxx", "greeting": "x" * 140},
            "tricky-characters": {"name": "{\\b1}A\\Nb %{n}", "greeting": "line {one}\nline two \\h\nthree\nfour\nfive ✨🎉❤️★"},
            "emoji-only-name": {"name": "🎉🎉", "greeting": "Happy birthday!"},
            "tamil-and-arabic": {"name": "தமிழ்", "greeting": "مرحبا"},
            "blank-name": {"name": "   ", "greeting": "  hello  "},
        }
        for label, args in variants.items():
            check_video(s.call(args), tmp, label, a.frames, max_s)

        print("errors")
        png_as_jpeg = dict(photos["png"], mime_type="image/jpeg")
        garbage_png = {"data": base64.b64encode(b"\x89PNG\r\n\x1a\n" + b"\x00" * 64).decode(), "mime_type": "image/png"}
        cases = [
            ("unknown slot", {"name": "Asha", "colour": "red"}, "INVALID_INPUT"),
            ("name 41 characters", {"name": "a" * 41}, "INVALID_INPUT"),
            ("empty name", {"name": ""}, "INVALID_INPUT"),
            ("name not text", {"name": 7}, "INVALID_INPUT"),
            ("greeting 141 characters", {"greeting": "अ" * 141}, "INVALID_INPUT"),
            ("photo not base64", {"photo": {"data": "@@@", "mime_type": "image/png"}}, "INVALID_INPUT"),
            ("photo gif type", {"photo": {"data": photos["png"]["data"], "mime_type": "image/gif"}}, "INVALID_INPUT"),
            ("photo bytes not its type", {"photo": png_as_jpeg}, "INVALID_INPUT"),
            ("photo unreadable", {"photo": garbage_png}, "INVALID_INPUT"),
            ("photo extra field", {"photo": dict(photos["png"], url="https://x")}, "INVALID_INPUT"),
            ("arguments not an object", ["x"], "INVALID_INPUT"),
        ]
        for label, args, code in cases:
            check_error(s.call(args), code, label)

        # Letters the tool has no font for are UNSUPPORTED, never drawn as
        # boxes; where it has one (common on Linux) the name is drawn.
        resp = s.call({"name": "你好"})
        r = (resp or {}).get("result") or {}
        if r.get("isError"):
            check_error(resp, "UNSUPPORTED", "Chinese name (no font for it here)")
        else:
            check(bool(r.get("content")), "Chinese name (a font for it here): drawn")

        print("cancellation")
        s.next_id += 1
        cid = s.next_id
        s.send({"jsonrpc": "2.0", "id": cid, "method": "tools/call",
                "params": {"name": "reference_greeting", "arguments": {"photo": photos["jpg"], "name": "Asha"}}})
        time.sleep(0.3)
        s.send({"jsonrpc": "2.0", "method": "notifications/cancelled", "params": {"requestId": cid, "reason": "test"}})
        check(s.wait(cid, timeout=8) is None, "a cancelled call gets no answer")
        r = s.request("ping")
        check(r and r.get("result") == {}, "still answers after a cancel")

        time.sleep(0.5)
        left = [n for n in os.listdir(work)]
        check(left == [], "no temporary files left (%s)" % left)
    finally:
        s.close()

    with open(logpath, "rb") as f:
        log = f.read().decode("utf-8", "replace")
    words = ["Asha", "Ravi", "आशा", "दीपावली", "शुभकामनाएँ! आपके", "Supercali", "मिले", "तमिழ்", "مرحبا", "你好", "Happy birthday"]
    leaked = [w for w in words if w in log]
    check(not leaked, "the server's log holds none of the person's words (%s)" % leaked)
    print("server log:\n  " + "\n  ".join(log.strip().splitlines()[-6:]))
    shutil.rmtree(tmp, ignore_errors=True)
    print()
    print("FAILED: %d" % len(FAILS) if FAILS else "all passed")
    for f in FAILS:
        print("  - " + f)
    sys.exit(1 if FAILS else 0)


if __name__ == "__main__":
    main()
