package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"unicode/utf8"
)

// How much a text tool's model reads at once (Tool Spec 1.23): its _meta
// batiyao/context. Apps put as much of a conversation in a question as the
// model holds, so the number must be what ONE request gets on the running
// model, never the one on the model's card, and add and selftest try it
// (ContextCase).

const (
	ContextMeta = "batiyao/context"

	// The smallest and largest window a tool may state, in tokens.
	LeastWindow = 2048
	MostWindow  = 2_000_000
	// MostAnswer is the most tokens a tool may say it writes in one answer,
	// as max_tokens; it is also at most half the window.
	MostAnswer = 8192

	// fillsTo is how much of a stated window the proof's text fills.
	fillsTo = 0.85
)

// Context is what a text tool says of its model: Window, the tokens one
// request gets, the question and its answer together, and Answer, the most
// of them one answer may take.
type Context struct {
	Window int `json:"window"`
	Answer int `json:"answer"`
}

// TakesContext says whether tools of a kind may state batiyao/context.
func TakesContext(kind string) bool { return kind == "text.generate" || kind == "text.transform" }

// ToolContext reads a tool's _meta batiyao/context; nil when it states
// none.
func (s *Spec) ToolContext(kind string, raw json.RawMessage) (*Context, error) {
	if !stated(raw) {
		return nil, nil
	}
	if !TakesContext(kind) {
		return nil, errors.New("only text.generate and text.transform have one")
	}
	var got map[string]json.RawMessage
	if json.Unmarshal(raw, &got) != nil {
		return nil, errors.New(`it isn't written like {"window": 32768, "answer": 4096}`)
	}
	c := &Context{}
	for _, n := range []struct {
		name        string
		to          *int
		least, most int
	}{{"window", &c.Window, LeastWindow, MostWindow}, {"answer", &c.Answer, 1, MostAnswer}} {
		if !stated(got[n.name]) {
			return nil, fmt.Errorf("it has no %s", n.name)
		}
		v, ok := wholeNumber(got[n.name])
		if !ok || v < n.least || v > n.most {
			return nil, fmt.Errorf("%s is %s; it is a whole number of %d to %d tokens", n.name, clipWord(string(got[n.name])), n.least, n.most)
		}
		*n.to = v
	}
	if c.Answer > c.Window/2 {
		return nil, fmt.Errorf("answer is %d, over half of its window of %d: that leaves too little room for the question", c.Answer, c.Window)
	}
	return c, nil
}

// RealWindow is what to do about a window that isn't so.
const RealWindow = "State the window that one request really gets on the running model (with Ollama, that is the num_ctx your tool sends), and a maxLength that fits in it"

// contextInput is the input of a text kind that carries the long text.
func contextInput(kind string) string {
	if kind == "text.transform" {
		return "text"
	}
	return "prompt"
}

// WindowUnused says, for the tool's owner, that the window it states brings
// nothing: its long text has no more than the usual length, which is far
// less than the window holds in English. Empty when it isn't so.
func (s *Spec) WindowUnused(kind string, c Context, toolSchema json.RawMessage) string {
	name := contextInput(kind)
	usual, takes := s.texts[kind][name], s.TextLimits(kind, toolSchema)[name]
	holds := 4 * (c.Window - c.Answer) // characters, in English
	if takes > usual.usual || usual.usual == usual.longest || holds < takes*3/2 {
		return ""
	}
	return fmt.Sprintf("its model holds %d tokens, but it takes at most %d characters of %s, about %d tokens in English, and Batiyao never sends more. If its price covers a longer one, give %s a larger maxLength: about %d fits",
		c.Window, takes, name, takes/4, name, min(holds, usual.longest))
}

// EstimateTokens is about how many tokens a text is, without the model's
// own word list: the rule both apps count by (PLATFORM_REQUIREMENTS
// §151.42). A third for each of the letters a to z and A to Z, and 1 for
// every other character but the space. It is meant to be too many rather
// than too few: English needs a quarter, but Hindi in Latin letters, Polish
// or Swahili a third.
func EstimateTokens(text string) int {
	letters, others := 0, 0
	for _, r := range text {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			letters++
		case r != ' ':
			others++
		}
	}
	return (letters+2)/3 + others
}

// The proof's words: short and common, so that each is about one token for
// any model, whatever its word list. None of codeWords is in them.
var (
	fillSubjects = strings.Fields("man woman boy girl dog cat bird horse teacher farmer doctor driver")
	fillVerbs    = strings.Fields("saw found liked took made wanted used left kept heard")
	fillObjects  = strings.Fields("house book door table chair road tree hill field boat hat cup")
	fillTimes    = strings.Fields("today then again later first now early often once before")
	codeWords    = strings.Fields("orange silver rocket tiger butter winter yellow planet pepper monkey garden guitar")
)

// ContextCase is the call that proves a tool's window: a text that fills up
// to 85% of it, or all the characters the tool takes when that is less,
// with one code word at its very beginning and one in the middle, and the
// question for both at its end. Case.Text is set when it is exactly as long
// as the tool says it takes. A server that cut the text off anywhere
// before the end loses one. The answer must have every one of Case.Words
// (LostWords). The words differ from call to call.
func (s *Spec) ContextCase(kind string, c Context, toolSchema json.RawMessage) (Case, error) {
	name := contextInput(kind)
	// A tenth of the window at most for the answer, so that the text fits
	// beside it: two words need no more.
	answer := min(c.Answer, 1024, c.Window/10)
	// 60 are for the code words, the question and the chat's own marks.
	tokens, chars := int(fillsTo*float64(c.Window))-60, s.TextLimits(kind, toolSchema)[name]
	two := rand.Perm(len(codeWords))[:2]
	first, second := codeWords[two[0]], codeWords[two[1]]
	const ask = "The text has two code words, one at its very beginning and one in the middle. Answer with only these two words."
	begin := "The first code word is " + first + ".\n\n"
	middle := "\n\nThe second code word is " + second + ".\n\n"
	end := ""
	if kind == "text.generate" {
		end = "\n\n" + ask
	}
	if chars -= utf8.RuneCountInString(begin + middle + end); chars < 0 {
		return Case{}, fmt.Errorf("it takes at most %d characters of %s, too few to try a window with", s.TextLimits(kind, toolSchema)[name], name)
	}
	const inLine = 7 // tokens: six words and a full stop
	var lines []string
	full := false // all the characters it takes are used
	for n := 0; (n+1)*inLine <= tokens; n++ {
		line := fmt.Sprintf("The %s %s the %s %s. ", fillSubjects[n%len(fillSubjects)], fillVerbs[n/3%len(fillVerbs)], fillObjects[n/5%len(fillObjects)], fillTimes[n/7%len(fillTimes)])
		if len(line) > chars {
			full = true
			break
		}
		chars -= len(line)
		lines = append(lines, line)
	}
	half := len(lines) / 2
	text := begin + strings.TrimSpace(strings.Join(lines[:half], "")) + middle + strings.TrimSpace(strings.Join(lines[half:], ""))
	if takes := s.TextLimits(kind, toolSchema)[name]; full {
		// Exactly as long as the tool says it takes, which it must take too.
		text += strings.Repeat(".", takes-utf8.RuneCountInString(text+end))
	}
	text += end
	in := map[string]any{name: text, "max_tokens": answer}
	if kind == "text.transform" {
		in["instruction"] = ask
	}
	req, _ := json.Marshal(map[string]any{"kind": kind, "spec": Version, "inputs": in})
	if err := s.CheckRequest(req); err != nil {
		return Case{}, err
	}
	args, err := json.Marshal(in)
	if err != nil {
		return Case{}, err
	}
	out := Case{Name: fmt.Sprintf("reads %d characters at once, for its window of %d tokens", utf8.RuneCountInString(text), c.Window), Arguments: args, Words: []string{first, second}}
	if full {
		out.Text = name
	}
	if about := len(lines) * inLine; about < (c.Window-c.Answer)*3/4 {
		// A larger window than this may be stated wrongly, and nobody sees it.
		out.Name = fmt.Sprintf("reads %d characters at once, about %d tokens (its window of %d holds more, which isn't tried: it takes no longer text)", utf8.RuneCountInString(text), about, c.Window)
	}
	return out, nil
}

// LostWords says what is wrong with an answer that lacks one of a case's
// words; empty when it has them all.
func (c Case) LostWords(answer string) string {
	low := strings.ToLower(answer)
	var at []string
	for i, w := range c.Words {
		if !strings.Contains(low, w) {
			at = append(at, []string{"at its very beginning", "in its middle"}[i])
		}
	}
	if len(at) == 0 {
		return ""
	}
	return fmt.Sprintf("the model didn't read the whole text: its answer (%q) lacks the code word %s. "+RealWindow+", and make the server refuse a text that is too long, never cut it",
		clipWord(strings.TrimSpace(answer)), strings.Join(at, " and the one "))
}
