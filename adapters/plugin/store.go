package plugin

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// cell keeps small things one file each, so requests running side by side
// never undo each other's changes. With no folder it keeps them in memory
// (a developer's simulator run, or a test).
type cell struct {
	dir string
	mu  sync.Mutex
	mem map[string][]byte
}

func (c *cell) name(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:16])
}

func (c *cell) put(key string, b []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dir == "" {
		if c.mem == nil {
			c.mem = map[string][]byte{}
		}
		c.mem[c.name(key)] = b
		return nil
	}
	if err := makeFolder(c.dir); err != nil {
		return err
	}
	return writeFile(filepath.Join(c.dir, c.name(key)), b)
}

func (c *cell) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dir == "" {
		b, ok := c.mem[c.name(key)]
		return b, ok
	}
	b, err := os.ReadFile(filepath.Join(c.dir, c.name(key)))
	return b, err == nil
}

func (c *cell) drop(key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dir == "" {
		delete(c.mem, c.name(key))
		return nil
	}
	if err := os.Remove(filepath.Join(c.dir, c.name(key))); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (c *cell) all() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out [][]byte
	for _, b := range c.mem {
		out = append(out, b)
	}
	list, _ := os.ReadDir(c.dir)
	for _, f := range list {
		if len(f.Name()) == 32 {
			if b, err := os.ReadFile(filepath.Join(c.dir, f.Name())); err == nil {
				out = append(out, b)
			}
		}
	}
	return out
}

// makeFolder makes a folder in a plugin's own, and never that one: a plugin
// may be removed while it still answers a request.
func makeFolder(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

// writeFile puts b at path whole or not at all, for its owner only.
func writeFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*") // 0600
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		// Windows refuses while another process reads the old one.
		for i := 0; i < 20; i++ {
			if err = os.Rename(f.Name(), path); err == nil {
				return nil
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	_ = os.Remove(f.Name())
	return err
}

// plain is an error the plugin gets as an Error, not a TypeError.
type plain string

func (p plain) Error() string { return string(p) }

// mbWords is a number of bytes in words, as phones say it.
func mbWords(n int) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%d MB", (n+1<<19)>>20)
	}
	return fmt.Sprintf("%d KB", (n+1023)>>10)
}

// storage is batiyao.plugin.storage: strings, 64 KB in all.
type storage struct{ cell }

type stored struct{ Key, Value string }

func (s *storage) entries() []stored {
	var out []stored
	for _, b := range s.all() {
		var e stored
		if json.Unmarshal(b, &e) == nil {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (s *storage) do(op, key, value string) (any, error) {
	switch op {
	case "get":
		b, ok := s.get(key)
		var e stored
		if !ok || json.Unmarshal(b, &e) != nil {
			return nil, nil
		}
		return e.Value, nil
	case "set":
		n := len(key) + len(value)
		for _, e := range s.entries() {
			if e.Key != key {
				n += len(e.Key) + len(e.Value)
			}
		}
		if most := limits().Storage; n > most {
			return nil, plain("storage is full: " + mbWords(most) + " at most")
		}
		b, _ := json.Marshal(stored{key, value})
		if err := s.put(key, b); err != nil {
			return nil, plain("storage couldn't be used")
		}
		return nil, nil
	case "delete":
		if s.drop(key) != nil {
			return nil, plain("storage couldn't be used")
		}
		return nil, nil
	case "keys":
		keys := []string{}
		for _, e := range s.entries() {
			keys = append(keys, e.Key)
		}
		return keys, nil
	}
	return nil, plain("storage has no " + clip(op, 20))
}

// cookies remembers which cookies each site gave this plugin, only to
// check the ones it sends: a mark for each, never the cookie itself. A site
// has one file, its newest marks last.
type cookies struct {
	cell
	one sync.Mutex
}

const maxCookies = 64 // for one site: the oldest go first

func (c *cookies) marks(origin string) (out []string) {
	if b, ok := c.get(origin); ok {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func (c *cookies) remember(origin string, set []string) {
	if len(set) == 0 {
		return
	}
	c.one.Lock()
	defer c.one.Unlock()
	marks := c.marks(origin)
	for _, s := range set {
		pair, _, _ := strings.Cut(s, ";")
		if pair = strings.TrimSpace(pair); pair == "" {
			continue
		}
		mark := c.name(origin + "\n" + pair)
		marks = append(slices.DeleteFunc(marks, func(m string) bool { return m == mark }), mark)
	}
	if n := len(marks) - maxCookies; n > 0 {
		marks = marks[n:]
	}
	b, _ := json.Marshal(marks)
	_ = c.put(origin, b)
}

// has says whether this very site (scheme, host and port) set the cookie.
func (c *cookies) has(origin, pair string) bool {
	return slices.Contains(c.marks(origin), c.name(origin+"\n"+pair))
}
