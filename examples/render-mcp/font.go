package main

import (
	"encoding/binary"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
)

// fontInfo is what drawing needs from a font file: the full name libass
// finds it by, the PostScript name libass reports it as, and its vertical
// metrics, read from the file's own tables (head, hhea, OS/2, name).
type fontInfo struct {
	id, path, mime string
	fullName       string // name ID 4: libass matches a TrueType font by it, never by its PostScript name
	psName         string
	upem           int
	asc, desc, gap int // hhea: ascender, descender (negative), line gap
	winAsc, winDsc int // OS/2: usWinAscent, usWinDescent
}

var psNameOK = regexp.MustCompile(`^[A-Za-z0-9._-]{1,63}$`)

// readFont reads a TrueType or OpenType file's tables.
func readFont(data []byte) (*fontInfo, error) {
	if len(data) < 12 {
		return nil, errors.New("too short to be a font")
	}
	n := int(binary.BigEndian.Uint16(data[4:]))
	tables := map[string][]byte{}
	for i := 0; i < n; i++ {
		rec := 12 + 16*i
		if rec+16 > len(data) {
			return nil, errors.New("its table directory is cut short")
		}
		tag := string(data[rec : rec+4])
		off := int(binary.BigEndian.Uint32(data[rec+8:]))
		size := int(binary.BigEndian.Uint32(data[rec+12:]))
		if off < 0 || size < 0 || off+size > len(data) {
			return nil, errors.New("a table runs past the end of the file")
		}
		tables[tag] = data[off : off+size]
	}
	head, hhea, os2, name := tables["head"], tables["hhea"], tables["OS/2"], tables["name"]
	if len(head) < 54 || len(hhea) < 36 || name == nil {
		return nil, errors.New("it lacks the head, hhea or name table")
	}
	f := &fontInfo{
		upem: int(binary.BigEndian.Uint16(head[18:])),
		asc:  int(int16(binary.BigEndian.Uint16(hhea[4:]))),
		desc: int(int16(binary.BigEndian.Uint16(hhea[6:]))),
		gap:  int(int16(binary.BigEndian.Uint16(hhea[8:]))),
	}
	if len(os2) >= 78 {
		f.winAsc = int(binary.BigEndian.Uint16(os2[74:]))
		f.winDsc = int(binary.BigEndian.Uint16(os2[76:]))
	}
	if f.upem < 16 || f.asc-f.desc <= 0 {
		return nil, errors.New("its metrics make no sense")
	}
	f.psName = nameRecord(name, 6)
	if !psNameOK.MatchString(f.psName) {
		return nil, errors.New("it has no usable PostScript name")
	}
	f.fullName = nameRecord(name, 4)
	if !fullNameOK(f.fullName) {
		return nil, errors.New("it has no full name an ASS style can carry")
	}
	return f, nil
}

// fullNameOK: a name an ASS style line can carry as its font: no comma (the
// field separator), no line break or control character, no leading "@"
// (vertical text), no space at either end, and not too long.
func fullNameOK(s string) bool {
	if s == "" || len(s) > 63 || s[0] == '@' || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if r == ',' || r == '{' || r == '}' || r == '\\' || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// nameRecord is one name (by nameID) from the name table, preferring the
// Windows Unicode record in US English, then any Windows Unicode record.
func nameRecord(t []byte, id uint16) string {
	if len(t) < 6 {
		return ""
	}
	count := int(binary.BigEndian.Uint16(t[2:]))
	strs := int(binary.BigEndian.Uint16(t[4:]))
	var mac, win string
	for i := 0; i < count; i++ {
		r := 6 + 12*i
		if r+12 > len(t) {
			break
		}
		platform := binary.BigEndian.Uint16(t[r:])
		enc := binary.BigEndian.Uint16(t[r+2:])
		if binary.BigEndian.Uint16(t[r+6:]) != id {
			continue
		}
		l := int(binary.BigEndian.Uint16(t[r+8:]))
		o := strs + int(binary.BigEndian.Uint16(t[r+10:]))
		if o+l > len(t) {
			continue
		}
		b := t[o : o+l]
		switch {
		case platform == 3 && (enc == 1 || enc == 10) && l%2 == 0:
			u := make([]uint16, l/2)
			for j := range u {
				u[j] = binary.BigEndian.Uint16(b[2*j:])
			}
			if binary.BigEndian.Uint16(t[r+4:]) == 0x409 {
				return string(utf16.Decode(u))
			}
			if win == "" {
				win = string(utf16.Decode(u))
			}
		case platform == 1 && enc == 0:
			mac = string(b)
		}
	}
	if win != "" {
		return win
	}
	return mac
}

// lineHeight is a line's height at an em of size pixels: ascender to
// descender plus the line gap, as the apps lay lines.
func (f *fontInfo) lineHeight(size float64) float64 {
	return size * float64(f.asc-f.desc+f.gap) / float64(f.upem)
}

// ascent is the distance from a line's top to its baseline.
func (f *fontInfo) ascent(size float64) float64 {
	return size * float64(f.asc) / float64(f.upem)
}

// assSize is the ASS font size that draws an em of size pixels: libass,
// like VSFilter, sizes fonts by usWinAscent + usWinDescent, not the em.
func (f *fontInfo) assSize(size float64) float64 {
	h := f.winAsc + f.winDsc
	if h <= 0 {
		h = f.asc - f.desc
	}
	return size * float64(h) / float64(f.upem)
}

// assAscent is how far below an ASS line's top libass puts its baseline.
func (f *fontInfo) assAscent(size float64) float64 {
	if f.winAsc+f.winDsc <= 0 {
		return f.ascent(size)
	}
	return size * float64(f.winAsc) / float64(f.upem)
}
