package plugin

import (
	"context"

	"github.com/tetratelabs/wazero/experimental"
)

// space is the sandbox's memory: a place for all of it, straight from the
// system, which gives it only as it is used. Go, asked for a piece this
// large, sometimes fills it with zeros first: 1 GB for a plugin that does
// nothing. It is never given back, so it is only for a process that ends
// with its plugin.
type space struct{ all, used []byte }

func (s *space) Reallocate(size uint64) []byte {
	if size > uint64(len(s.all)) || !grow(s.all, len(s.used), int(size)) {
		return nil
	}
	s.used = s.all[:size]
	return s.used
}

func (s *space) Free() {}

// withSpace has the next module made with ctx use one of at most n bytes,
// where the system has it.
func withSpace(ctx context.Context, n int64) context.Context {
	all := reserve(int(n))
	if all == nil {
		return ctx
	}
	return experimental.WithMemoryAllocator(ctx, experimental.MemoryAllocatorFunc(func(_, _ uint64) experimental.LinearMemory { return &space{all: all} }))
}
