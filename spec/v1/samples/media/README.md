# Sample media

The small files `add` and `selftest` send a tool in place of a person's own.

- `picture.png`, `picture2.png`, `clip.mp4`: colour test patterns (bars, a
  moving line, a counter), so a tool's frames can be told apart and checked.
  They show no one.
- `sound.wav`, `sound.mp3`, `sound.m4a`: a short test tone; `overlay.png`: a
  test overlay for template layouts.
- `person-market.jpg` and `walk.mp4` (since Tool Spec 1.17), for
  `video.recast`, which needs a person to replace. **Nobody in them exists**,
  the shoppers behind her included. Both were made with AI on a Batiyao test
  machine, with prompt enrichment off, so the prompt below is exactly what
  the model got:
  - `person-market.jpg`: an invented woman in front of a busy market street,
    so a tool that takes the picture's place instead of the video's shows it
    at once. Model minimax-h3-image, aspect 4:5, seed 271828, shrunk to
    410×512 (JPEG quality 85). Prompt: "Head-and-shoulders portrait photo of
    an invented adult woman in her thirties, short curly black hair, warm
    brown skin, light grey crew-neck sweater, looking straight at the camera
    with a calm slight smile, standing in a busy outdoor market street with
    colourful fruit stalls, awnings and shoppers behind her, daylight, sharp
    focus, natural skin texture"
  - `walk.mp4`: an invented man walking toward the camera and waving. Model
    minimax-h3-i2v-768p, aspect 9:16, duration 5 s, seed 314159; its first
    2.5 s, 480×864, H.264 yuv420p, 24 fps, no sound. Prompt: "Full-body shot
    of an invented adult man in his forties, short brown hair and beard, navy
    t-shirt, khaki trousers, white sneakers, walking slowly toward the camera
    and waving with his right hand, plain off-white studio background, even
    soft lighting, static camera"
- `voice.m4a` (since Tool Spec 1.21), for `audio.voice`, which needs somebody
  speaking. **Nobody has this voice.** It was made with AI on a Batiyao test
  machine, from a written description and from no recording. It says: "The
  morning was quiet, and the street smelled of rain. I made tea." (4.8 s, AAC,
  mono, 24 kHz; its longest pause was shortened). Model
  Qwen3-TTS-12Hz-1.7B-VoiceDesign, seed 23. Description:
  "A calm adult woman in her thirties with a warm, medium-pitched, clear
  voice; neutral standard English accent; relaxed, unhurried pace; gentle and
  even, as if telling a quiet story."
- `hum.m4a` and `band.m4a` (since Tool Spec 1.22), for `music.accompany`'s
  `reference`: a hum when it is for its tune, a short piece when it is for its
  style. **Nobody sings or plays in them:** a small program computed both from
  sine waves, plucked-string models and noise, with no recording and no AI
  model, and the tunes were invented for it. AAC, mono, 44.1 kHz.
  - `hum.m4a` (4.6 s): one line at 100 beats a minute, in D major: D4, F♯4,
    A4, B4, A4, F♯4, E4, D4, for 1, ½, ½, 1, 1, ½, ½ and 2 beats.
  - `band.m4a` (4.7 s): two bars at 104 beats a minute, A minor then F major:
    drums, bass and a plucked guitar.

A sample request gets a file here when one of its files names it (`"name":
"walk.mp4"`); otherwise it gets the test pattern or tone of its type.
