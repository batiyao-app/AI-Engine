# Capabilities

Each page is everything a supplier's MCP tool needs for one capability: the exact `inputSchema`, what to return, and an example. Read [MCP-INTERFACE.md](../MCP-INTERFACE.md) first.

These pages are generated from the Tool Spec (`go run ./cmd/capdocs`); don't edit them by hand.

| Capability | What it does | Returns |
|---|---|---|
| [`audio.separate`](audio.separate.md) | Split the person's own track into vocals, drums, bass and other. | one file per stem (audio/mpeg) |
| [`audio.speech`](audio.speech.md) | Read text aloud in a voice from Batiyao's voice list. | 1 file (audio/mpeg) |
| [`audio.transcribe`](audio.transcribe.md) | Turn speech in the person's recording into text. | text |
| [`audio.voice`](audio.voice.md) | Read text aloud in the voice of a short recording. | 1 file (audio/mpeg) |
| [`image.edit`](image.edit.md) | Change the person's picture by a prompt: restyle, change, extend, upscale or remove the background. | 1 file (image/png, image/jpeg) |
| [`image.generate`](image.generate.md) | Make pictures from a prompt. | `count` files, 1 to 4 (image/png, image/jpeg) |
| [`music.accompany`](music.accompany.md) | Build a band around a single part of the person's (an a-cappella vocal, a guitar). | 1 file (audio/mpeg) |
| [`music.extend`](music.extend.md) | Continue the person's own track, or one from Batiyao's music library. | 1 file (audio/mpeg) |
| [`music.generate`](music.generate.md) | Make music from a prompt, with or without lyrics. | 1 file (audio/mpeg) |
| [`music.layer`](music.layer.md) | Add one new part to the person's track (a bass line, strings, a backing vocal...). | 1 file (audio/mpeg) |
| [`music.repaint`](music.repaint.md) | Remake one stretch of the person's track (3 to 90 seconds); the rest stays identical. | 1 file (audio/mpeg) |
| [`music.restyle`](music.restyle.md) | Give the person's own track, or one from Batiyao's music library, a new style or new vocals. | 1 file (audio/mpeg) |
| [`template`](template.md) | Make a template's result on the supplier's machine: the person's slot values in, one finished picture or video out, at the tool's one price. | 1 file (video/mp4, image/jpeg, image/png, image/webp) |
| [`template.render`](template.render.md) | Render a batiyao-layout/1 template exactly as Batiyao's apps draw it (README, Drawing a layout): the layout, the files and fonts it names, the person's values and any step results in; one finished video, or its picture version, out. | 1 file (video/mp4, image/jpeg, image/png) |
| [`text.generate`](text.generate.md) | Write text from a prompt: answers, writing, captions. | text |
| [`text.transform`](text.transform.md) | Change the person's text, document or picture by an instruction: translate, summarise, rewrite, describe a picture. | text |
| [`video.animate`](video.animate.md) | Animate the person's picture into a short video that opens on the picture itself (or closes on it, with frame last), or, with end_image, opens on the picture and closes on the second one. | 1 file (video/mp4) |
| [`video.generate`](video.generate.md) | Make a short video from a prompt, or from a prompt and reference pictures of who or what should appear; the video doesn't open or close on a reference used unchanged. | 1 file (video/mp4) |
| [`video.motion`](video.motion.md) | The person in the picture performs the movements of the video (motion copy). | 1 file (video/mp4) |
| [`video.recast`](video.recast.md) | Put the person in the picture in the place of a person in the video (recast): the video's place, camera, other people and sound stay, and only that person changes, taking at least the picture's person's face (and their hair and clothes where the model can) while keeping the replaced person's movements and expressions. | 1 file (video/mp4) |
| [`video.restyle`](video.restyle.md) | Restyle the person's own clip by a prompt. | 1 file (video/mp4) |
| [`video.speak`](video.speak.md) | A person in the picture speaks or sings the recording, lip-synced; the recording is the soundtrack. | 1 file (video/mp4) |
