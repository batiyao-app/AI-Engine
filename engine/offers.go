package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"sync"
	"time"

	"github.com/batiyao-app/AI-Engine/spec"
)

// A server added with while_held (engine 0.24.0) is offered only while an
// app holds it open through the control API: the Batiyao desktop app
// serves the templates a person chose to share this way, and a closed app
// must never leave them offered, since a request that fails rests the
// whole machine on Batiyao's side (desktop CONTRACT §5.8). The held state
// lives in this process, not in config.json: when the engine restarts the
// tools stay hidden until the app opens them again.

// OfferGrace is how long a released offer waits before its tools leave
// the hello: an app reopening at once (a dropped stream) causes no second
// reconnect.
var OfferGrace = 3 * time.Second

// Errors Offer answers with, for the control API's status codes.
var (
	ErrNoServer     = errors.New("no such server")
	ErrNotWhileHeld = errors.New("this server isn't added with while_held")
)

// OfflineMessage is what people read when a request reaches an app that
// has just closed (CONTRACT §5.8).
const OfflineMessage = "This computer just went offline, so it wasn't made. Nothing was charged."

type heldOffer struct {
	n     int
	url   string                     // this run's address; "" for the saved one
	cards map[string]json.RawMessage // tool name → its card as read when opened (nil for a tool without one)
	hide  *time.Timer                // set while a release waits out OfferGrace
}

var offers = struct {
	sync.Mutex
	held    map[string]*heldOffer
	gen     uint64        // counts the changes the hello sees
	changed chan struct{} // closed and replaced at each such change
}{held: map[string]*heldOffer{}, changed: make(chan struct{})}

// offersChanged marks a change the hello sees. The caller holds offers.
func offersChanged() {
	offers.gen++
	close(offers.changed)
	offers.changed = make(chan struct{})
}

// offerChange is closed at the next change, and offerGen counts them.
func offerChange() (<-chan struct{}, uint64) {
	offers.Lock()
	defer offers.Unlock()
	return offers.changed, offers.gen
}

// heldNow is the open offer of a server, if any: its address for this run
// and its tools' cards. A release still waiting out its grace doesn't count.
func heldNow(server string) (url string, cards map[string]json.RawMessage, ok bool) {
	offers.Lock()
	defer offers.Unlock()
	h := offers.held[server]
	if h == nil || h.n == 0 {
		return "", nil, false
	}
	return h.url, h.cards, true
}

// offeredNow says whether the hello carries a server's tools: held, or
// released less than OfferGrace ago.
func offeredNow(server string) (cards map[string]json.RawMessage, ok bool) {
	offers.Lock()
	defer offers.Unlock()
	h := offers.held[server]
	if h == nil {
		return nil, false
	}
	return h.cards, true
}

// CheckHeldURL checks the address an app names for this run: plain http to
// 127.0.0.1 with a port, nothing else, since the server's saved token goes
// to it.
func CheckHeldURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return errors.New("the address must be http://127.0.0.1:<port>/<path>")
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil || host != "127.0.0.1" || port == "" {
		return errors.New("the address must be http://127.0.0.1:<port>/<path>")
	}
	return nil
}

// OfferSkip is a tool an offer leaves out, and why.
type OfferSkip struct {
	Tool    string `json:"tool"`
	Problem string `json:"problem"`
}

// OfferResult is what an opened offer puts in the hello: the tools
// offered, those left out and why, and whether the server is paused by
// hand (held, but offering nothing).
type OfferResult struct {
	Tools   []string    `json:"tools"`
	Skipped []OfferSkip `json:"skipped"`
	Paused  bool        `json:"paused"`
}

// Offer puts a while_held server's tools in what this machine offers until
// release is called. Its tools are read again first, at url when given
// (this run's address): a card that changed goes to Batiyao as changed,
// and a tool that was never added, or whose card no longer passes against
// the inputs it was added with, is left out, in Skipped.
//
// For a changed design the app adds the server again first (the new
// inputs and card, checked), then opens a new offer, then closes the old
// one: the held cards are those of the newest offer.
func (e *Engine) Offer(ctx context.Context, server, url string) (OfferResult, func(), error) {
	res := OfferResult{Tools: []string{}, Skipped: []OfferSkip{}}
	srv, ok := e.server(server)
	if !ok {
		return res, nil, ErrNoServer
	}
	if !srv.WhileHeld {
		return res, nil, ErrNotWhileHeld
	}
	if url != "" {
		if err := CheckHeldURL(url); err != nil {
			return res, nil, err
		}
		srv.URL = url
	}
	cards, skipped, err := e.readCards(ctx, srv)
	if err != nil {
		return res, nil, err
	}
	res.Skipped, res.Paused = skipped, srv.Paused
	for _, t := range e.cfg.Tools {
		if _, ok := cards[t.Name]; ok && t.Server == server {
			res.Tools = append(res.Tools, t.Name)
		}
	}
	offers.Lock()
	h := offers.held[server]
	changed := false
	if h == nil {
		h = &heldOffer{}
		offers.held[server] = h
		changed = true
	}
	if h.hide != nil {
		h.hide.Stop()
		h.hide = nil
	}
	if h.url != url || !sameCards(h.cards, cards) {
		changed = true // another address, or cards that changed since
	}
	h.n++
	h.url, h.cards = url, cards
	if changed && !srv.Paused {
		offersChanged()
	}
	offers.Unlock()
	var once sync.Once
	return res, func() {
		once.Do(func() {
			offers.Lock()
			defer offers.Unlock()
			h.n--
			if h.n > 0 {
				return
			}
			h.hide = time.AfterFunc(OfferGrace, func() {
				offers.Lock()
				defer offers.Unlock()
				if h.n == 0 && offers.held[server] == h {
					delete(offers.held, server)
					offersChanged()
				}
			})
		})
	}, nil
}

// readCards lists a server's tools and keeps, for each one this machine
// added, its card as it is now (nil for a tool that isn't a template).
// Everything else is in skipped, with why.
func (e *Engine) readCards(ctx context.Context, srv MCPServer) (cards map[string]json.RawMessage, skipped []OfferSkip, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, err := dialMCP(ctx, srv)
	if err != nil {
		return nil, nil, fmt.Errorf("could not connect to %s: %w", srv.Name, err)
	}
	defer c.Close()
	list, err := c.listTools(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("tools/list: %w", err)
	}
	added := map[string]EnrolledTool{}
	for _, t := range e.cfg.Tools {
		if t.Server == srv.Name {
			added[t.Name] = t
		}
	}
	cards, skipped = map[string]json.RawMessage{}, []OfferSkip{}
	listed := map[string]bool{}
	for _, t := range list {
		listed[t.Name] = true
		et, ok := added[t.Name]
		switch {
		case !ok:
			if t.metaString("batiyao/kind") != "" {
				skipped = append(skipped, OfferSkip{t.Name, "not added on this machine yet: add the server again to offer it"})
			}
			continue
		case t.metaString("batiyao/kind") != et.Kind || t.metaString("batiyao/model") != et.Model:
			skipped = append(skipped, OfferSkip{t.Name, "its kind or model changed since it was added: add the server again"})
			continue
		case et.Kind != spec.TemplateKind:
			cards[t.Name] = nil
			continue
		}
		card := t.Meta["batiyao/template"]
		if len(card) == 0 {
			skipped = append(skipped, OfferSkip{t.Name, "a template tool carries its card in _meta batiyao/template"})
			continue
		}
		if err := e.spec.CheckTemplateTool(card, et.Model, et.InputSchema); err != nil {
			skipped = append(skipped, OfferSkip{t.Name, "batiyao/template: " + err.Error() + " (after a change to its inputs, add the server again)"})
			continue
		}
		cards[t.Name] = card
	}
	for name := range added {
		if !listed[name] {
			skipped = append(skipped, OfferSkip{name, "the server no longer lists it"})
		}
	}
	sort.Slice(skipped, func(i, j int) bool { return skipped[i].Tool < skipped[j].Tool })
	return cards, skipped, nil
}

// Paused says whether a server was paused by hand.
func (e *Engine) Paused(server string) bool {
	srv, ok := e.server(server)
	return ok && srv.Paused
}

func sameCards(a, b map[string]json.RawMessage) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		w, ok := b[k]
		if !ok || string(v) != string(w) {
			return false
		}
	}
	return true
}

// WelcomedGen is the offer generation of the hello Batiyao last welcomed.
func (e *Engine) WelcomedGen() uint64 { return e.welcomed.Load() }

// OfferGen is the current offer generation: once WelcomedGen reaches it,
// Batiyao has the tools as they are now.
func OfferGen() uint64 {
	_, g := offerChange()
	return g
}

// holdsOffers says whether any server here waits on an app.
func (e *Engine) holdsOffers() bool {
	for _, s := range e.cfg.Servers {
		if s.WhileHeld {
			return true
		}
	}
	return false
}

// closedApp says whether a server is one an app holds open (while_held)
// and no app holds it now, waiting up to wait for a closing app's stream
// to end: a call that failed as the app quit or crashed.
func (e *Engine) closedApp(server string, wait time.Duration) bool {
	srv, ok := e.server(server)
	if !ok || !srv.WhileHeld {
		return false
	}
	deadline := time.Now().Add(wait)
	for {
		if _, _, held := heldNow(server); !held {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Offered says whether a server's tools are in what this machine offers
// now: not paused, and, for a while_held one, held open by its app.
func (e *Engine) Offered(server string) bool {
	srv, ok := e.server(server)
	if !ok || srv.Paused || e.withdrawn(server) {
		return false
	}
	if srv.WhileHeld {
		_, held := offeredNow(server)
		return held
	}
	return true
}
