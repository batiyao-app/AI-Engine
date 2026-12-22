#!/bin/sh
# Test wrapper for FFMPEG: pretends drawtext is missing.
#   NOTEXT_MODE=hide  -> drawtext is left out of `ffmpeg -filters` (the server should never try it)
#   NOTEXT_MODE=fail  -> drawtext is listed but every graph using it fails (the server should fall back)
FF=/opt/homebrew/bin/ffmpeg
if [ "$NOTEXT_MODE" = hide ] && [ "$2" = "-filters" ]; then
  "$FF" "$@" | grep -v ' drawtext '
  exit 0
fi
for a in "$@"; do
  case "$a" in *drawtext*) echo "No such filter: 'drawtext' (test wrapper)" >&2; echo "$a" | grep -q drawtext && echo called >> "$NOTEXT_LOG"; exit 8;; esac
done
exec "$FF" "$@"
