#!/usr/bin/env python3
"""Title cards in several scripts: writes one PNG contact sheet.

usage: scripts.py <videomcp binary> <output dir>
"""
import base64, json, os, subprocess, sys

BIN, OUT = sys.argv[1], sys.argv[2]
prompts = {
    "my": "ကလေးများ ပင်လယ်ကမ်းခြေတွင် စွန်လွှတ်သည်",
    "hi": "समुद्र तट पर सूर्यास्त के समय लाल पतंग उड़ती है",
    "zh": "孩子们在日落时分的海滩上放红色的风筝",
    "am": "ልጆች በባህር ዳርቻ ላይ ካይት ይበርራሉ",
    "ar": "يطير الأطفال طائرة ورقية حمراء على الشاطئ",
    "en": "Children fly a red kite on a windy beach at sunset",
}
os.makedirs(os.path.join(OUT, "tmp"), exist_ok=True)
lines = [json.dumps({"jsonrpc": "2.0", "id": 0, "method": "initialize", "params": {}})]
for i, (lang, p) in enumerate(prompts.items()):
    lines.append(json.dumps({"jsonrpc": "2.0", "id": i + 1, "method": "tools/call",
                             "params": {"name": "generate", "arguments": {"prompt": p, "duration_s": 5, "aspect_ratio": "16:9"}}}))
r = subprocess.run([BIN], input="\n".join(lines) + "\n", capture_output=True, text=True,
                   env=dict(os.environ, TMPDIR=os.path.join(OUT, "tmp")))
ans = {json.loads(l)["id"]: json.loads(l) for l in r.stdout.splitlines()}
pngs = []
for i, lang in enumerate(prompts):
    res = ans[i + 1]["result"]
    if res.get("isError"):
        print(lang, "ERROR", res["structuredContent"])
        continue
    mp4 = os.path.join(OUT, f"script-{lang}.mp4")
    open(mp4, "wb").write(base64.b64decode(res["content"][0]["resource"]["blob"]))
    png = mp4 + ".png"
    subprocess.run(["ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-i", mp4, "-frames:v", "1", "-vf", "scale=480:-2", png], check=True)
    pngs.append(png)
    print(lang, "ok")
args = []
for p in pngs:
    args += ["-i", p]
subprocess.run(["ffmpeg", "-hide_banner", "-loglevel", "error", "-y", *args, "-filter_complex",
                "".join(f"[{i}]" for i in range(len(pngs))) + f"xstack=inputs={len(pngs)}:layout=0_0|w0_0|w0+w1_0|0_h0|w0_h0|w0+w1_h0",
                os.path.join(OUT, "sheet-scripts.png")], check=True)
print("left behind:", os.listdir(os.path.join(OUT, "tmp")) or "none")
