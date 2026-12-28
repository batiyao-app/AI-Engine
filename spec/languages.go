package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/text/language"
)

// Which languages a tool knows (_meta batiyao/languages). A list is a
// limit: Batiyao sends the tool only requests in those languages. Since
// Tool Spec 1.20 a tool may say it knows any (["*"]). A tool without the
// list hasn't said, and gets every request.

const (
	LanguagesMeta = "batiyao/languages"

	// AnyLanguage, alone in the list, says the tool knows any language
	// (1.20). Engines before 0.30.0 refuse it.
	AnyLanguage = "*"
)

var languageCode = regexp.MustCompile(`^[a-z]{2,3}$`)

// otherCodes are codes with another way to write them: the second
// three-letter code some languages have, and Mandarin and Filipino, which
// Batiyao writes as Chinese and Tagalog. By the two-letter code to write.
var otherCodes = map[string]string{
	"cmn": "zh", "fil": "tl",
	"alb": "sq", "arm": "hy", "baq": "eu", "bur": "my", "chi": "zh", "cze": "cs", "dut": "nl", "fre": "fr", "geo": "ka", "ger": "de",
	"gre": "el", "ice": "is", "mac": "mk", "mao": "mi", "may": "ms", "per": "fa", "rum": "ro", "slo": "sk", "tib": "bo", "wel": "cy",
}

// Languages reads a tool's _meta batiyao/languages: two-letter codes (ISO
// 639-1), a three-letter one (ISO 639-3) for a language without a
// two-letter one, or "*" alone. An empty list says nothing.
func Languages(raw json.RawMessage) ([]string, error) {
	var list []string
	if json.Unmarshal(raw, &list) != nil {
		return nil, errors.New(`must be a list of language codes, like ["hi", "my"], or ["*"] for any language`)
	}
	for _, l := range list {
		if l == AnyLanguage {
			if len(list) > 1 {
				return nil, errors.New(`has "*" (any language) next to other codes: write ["*"] alone, or only the codes`)
			}
			continue
		}
		if !languageCode.MatchString(l) {
			short, _, _ := strings.Cut(strings.ReplaceAll(strings.ToLower(l), "_", "-"), "-")
			if two := twoLetters(short); two != "" {
				short = two
			}
			if languageCode.MatchString(short) {
				return nil, fmt.Errorf("has %q: write %s, the language alone, without a region or capitals", l, short)
			}
			return nil, fmt.Errorf("has %q, which isn't a language code (hi for Hindi, or bho for Bhojpuri, which has no two-letter code)", l)
		}
		if two := twoLetters(l); two != "" {
			return nil, fmt.Errorf("has %s: write %s, that language's two-letter code", l, two)
		}
	}
	return list, nil
}

// twoLetters is the two-letter code of the language a three-letter code
// names, or "" when there is none.
func twoLetters(code string) string {
	if len(code) != 3 {
		return ""
	}
	if two, ok := otherCodes[code]; ok {
		return two
	}
	if b, err := language.ParseBase(code); err == nil && len(b.String()) == 2 {
		return b.String()
	}
	return ""
}

// TryLanguage is the language to try a tool in: the first it lists, or ""
// (the sample's own) when it knows any or hasn't said.
func TryLanguage(list []string) string {
	if len(list) == 0 || list[0] == AnyLanguage {
		return ""
	}
	return list[0]
}

// LanguagesMean is what a tool of a kind says with its list, or "" for a
// kind it isn't about: there a tool leaves it out, and apps ignore it.
func LanguagesMean(kind string) string {
	switch kind {
	case "audio.speech", "audio.voice":
		return "the languages it speaks"
	case "audio.transcribe":
		return "the languages it hears (it writes in the same one)"
	case "text.generate", "text.transform":
		return "the languages it answers in (it reads at least those)"
	case "music.generate", "music.extend", "music.repaint", "music.restyle", "music.layer", "music.accompany":
		return "the languages of the words it sings; it says nothing about songs without words"
	case "video.speak":
		return "the languages of the voices it moves lips to"
	case TemplateKind:
		return "the language of the template's own words"
	}
	return ""
}

// ListedLanguage is a request's arguments with the language as the tool lists
// it: "fil", as a phone may say it, for a tool that lists "tl". What follows
// the language (a region) stays. Any other arguments come back untouched.
func ListedLanguage(args json.RawMessage, list []string) json.RawMessage {
	asked := ArgumentsLanguage(args)
	short, rest, region := strings.Cut(asked, "-")
	two := twoLetters(short)
	if two == "" || slices.Contains(list, short) || !slices.Contains(list, two) {
		return args
	}
	if region {
		two += "-" + rest
	}
	var all map[string]json.RawMessage
	if json.Unmarshal(args, &all) != nil {
		return args
	}
	all["language"], _ = json.Marshal(two)
	out, err := json.Marshal(all)
	if err != nil {
		return args
	}
	return out
}

// ArgumentsLanguage is the language input of a tool's arguments, or "".
func ArgumentsLanguage(args json.RawMessage) string {
	var a struct {
		Language string `json:"language"`
	}
	_ = json.Unmarshal(args, &a)
	return a.Language
}
