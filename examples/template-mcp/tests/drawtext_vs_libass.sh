#!/bin/sh
# Shows why templatemcp draws words with libass (the `ass` filter) and not
# with drawtext: the same Hindi words, drawn both ways with the same font, into
# one picture. With ffmpeg 7.0.1 drawtext puts the ि (i) matra after its
# consonant (मिले comes out as मलिे), because its HarfBuzz shaping is not told the
# script is Devanagari. libass shapes it correctly.
#
#   sh tests/drawtext_vs_libass.sh OUT.png [FONT_FAMILY]
#
# Top line: drawtext (textfile, fontfile from fc-match). Bottom: libass.
set -eu
out=${1:?usage: drawtext_vs_libass.sh OUT.png [FONT_FAMILY]}
family=${2:-$(fc-match -f '%{family[0]}' 'sans-serif:lang=hi')}
file=$(fc-match -f '%{file}' "$family")
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
printf 'मिले खुशियाँ कि' > "$dir/words.txt"
cat > "$dir/words.ass" <<EOF
[Script Info]
ScriptType: v4.00+
PlayResX: 720
PlayResY: 240

[V4+ Styles]
Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding
Style: W,$family,72,&H00000000,&H00000000,&H00000000,&H00000000,0,0,0,0,100,100,0,0,1,0,0,7,20,20,130,1

[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text
Dialogue: 0,0:00:00.00,0:00:01.00,W,,0,0,0,,मिले खुशियाँ कि
EOF
cd "$dir"
ffmpeg -hide_banner -loglevel error -y -f lavfi -i color=c=white:s=720x240:d=1:r=1 \
  -vf "drawtext=fontfile='$file':textfile=words.txt:expansion=none:fontsize=72:fontcolor=black:x=20:y=20,ass=filename=words.ass:shaping=complex" \
  -frames:v 1 -update 1 out.png
cd - >/dev/null
mv "$dir/out.png" "$out"
echo "font: $family ($file)"
echo "wrote $out (top: drawtext, bottom: libass)"
