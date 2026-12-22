package middleware

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"sync"
)

// Resolver assembles the effective middleware pipeline per-operation.
// It evaluates all registrations against the current context, bucket, and key,
// then returns an ordered pipeline: by priority for writes, and in the order
// that undoes those writes for reads.
type Resolver struct {
	mu            sync.RWMutex
	registrations []Registration
	cache         *scopeCache
}

// NewResolver creates a new pipeline resolver with LRU caching.
func NewResolver() *Resolver {
	return &Resolver{
		cache: newScopeCache(1024),
	}
}

// Register adds a middleware registration. Thread-safe.
func (r *Resolver) Register(reg Registration) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if reg.Scope == nil {
		reg.Scope = ScopeGlobal{}
	}
	r.registrations = append(r.registrations, reg)
	r.cache.Invalidate()
}

// Remove removes all registrations matching the given middleware name and scope.
// If scope is nil, removes all registrations with the given name.
func (r *Resolver) Remove(name string, scope Scope) {
	r.mu.Lock()
	defer r.mu.Unlock()

	filtered := r.registrations[:0]
	for _, reg := range r.registrations {
		if reg.Middleware.Name() == name {
			if scope == nil || reg.effectiveScope().String() == scope.String() {
				continue // remove this one
			}
		}
		filtered = append(filtered, reg)
	}
	r.registrations = filtered
	r.cache.Invalidate()
}

// Registrations returns a copy of all current registrations.
func (r *Resolver) Registrations() []Registration {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]Registration, len(r.registrations))
	copy(result, r.registrations)
	return result
}

// ResolveRead returns the read middleware for the given operation, in the
// order their WrapReader methods are applied to the stored bytes.
//
// Reads undo writes, so a middleware that also runs on the write path is
// placed by where it sits there: the last one to touch the data on the way
// in is the first one on the way out. Read-only middleware (a watermark)
// undoes nothing. It keeps following every middleware sorted before it, so
// one registered after encryption still sees decrypted content.
func (r *Resolver) ResolveRead(ctx context.Context, bucket, key string) []ReadMiddleware {
	cacheKey := fmt.Sprintf("r:%s:%s", bucket, key)

	if cached := r.cache.getRead(cacheKey); cached != nil {
		return cached
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	ordered := readOrder(r.matching(ctx, bucket, key))
	result := make([]ReadMiddleware, len(ordered))
	for i, m := range ordered {
		result[i] = m.read
	}

	r.cache.putRead(cacheKey, result)
	return result
}

// ResolveWrite returns the write middleware for the given operation, in the
// order data flows through them: by priority, then registration order.
func (r *Resolver) ResolveWrite(ctx context.Context, bucket, key string) []WriteMiddleware {
	cacheKey := fmt.Sprintf("w:%s:%s", bucket, key)

	if cached := r.cache.getWrite(cacheKey); cached != nil {
		return cached
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	_, writes := r.matching(ctx, bucket, key)
	result := make([]WriteMiddleware, len(writes))
	for i, m := range writes {
		result[i] = m.write
	}

	r.cache.putWrite(cacheKey, result)
	return result
}

type orderedMiddleware struct {
	mw       Middleware
	read     ReadMiddleware
	write    WriteMiddleware
	priority int
	index    int // position in the resolver's registrations
}

// matching returns the middleware active on each path for the operation,
// both sorted by priority and then registration order. The caller holds r.mu.
func (r *Resolver) matching(ctx context.Context, bucket, key string) (reads, writes []orderedMiddleware) {
	for i, reg := range r.registrations {
		if !reg.effectiveScope().Match(ctx, bucket, key) {
			continue
		}
		dir := reg.effectiveDirection()
		m := orderedMiddleware{mw: reg.Middleware, priority: reg.Priority, index: i}
		if rm, ok := reg.Middleware.(ReadMiddleware); ok && dir&DirectionRead != 0 {
			m.read = rm
			reads = append(reads, m)
		}
		if wm, ok := reg.Middleware.(WriteMiddleware); ok && dir&DirectionWrite != 0 {
			m.write = wm
			writes = append(writes, m)
		}
	}
	sortByPriority(reads)
	sortByPriority(writes)
	return reads, writes
}

func sortByPriority(ms []orderedMiddleware) {
	sort.Slice(ms, func(i, j int) bool {
		if ms[i].priority != ms[j].priority {
			return ms[i].priority < ms[j].priority
		}
		return ms[i].index < ms[j].index
	})
}

// readOrder arranges reads so that they undo writes. Both arguments are
// sorted by priority. Reads with a counterpart in writes come out in reverse
// write order; every other read stays behind all the reads sorted before it.
func readOrder(reads, writes []orderedMiddleware) []orderedMiddleware {
	writePos := pairWithWrites(reads, writes)

	// The paired reads, last write first.
	undo := make([]int, 0, len(reads))
	for i, pos := range writePos {
		if pos >= 0 {
			undo = append(undo, i)
		}
	}
	sort.Slice(undo, func(a, b int) bool { return writePos[undo[a]] > writePos[undo[b]] })
	undoPos := make(map[int]int, len(undo))
	for pos, i := range undo {
		undoPos[i] = pos
	}

	result := make([]orderedMiddleware, 0, len(reads))
	done, need := 0, 0 // how much of undo is emitted, and has to be by now
	for i, m := range reads {
		if writePos[i] >= 0 {
			need = max(need, undoPos[i]+1)
			continue
		}
		for ; done < need; done++ {
			result = append(result, reads[undo[done]])
		}
		result = append(result, m)
	}
	for ; done < len(undo); done++ {
		result = append(result, reads[undo[done]])
	}
	return result
}

// pairWithWrites returns, for each read, the position in writes of the
// middleware it undoes, or -1. A two-way registration is its own
// counterpart. One split into WithWriteMiddleware and WithReadMiddleware is
// matched by instance, then by name.
func pairWithWrites(reads, writes []orderedMiddleware) []int {
	pos := make([]int, len(reads))
	for i := range pos {
		pos[i] = -1
	}
	taken := make([]bool, len(writes))

	pair := func(same func(read, write orderedMiddleware) bool) {
		for i, rd := range reads {
			if pos[i] >= 0 {
				continue
			}
			// From the end, so that when a name repeats and nothing tells
			// the layers apart, reads keep the order they were listed in.
			for j := len(writes) - 1; j >= 0; j-- {
				if !taken[j] && same(rd, writes[j]) {
					pos[i], taken[j] = j, true
					break
				}
			}
		}
	}
	pair(func(rd, wr orderedMiddleware) bool { return rd.index == wr.index })
	pair(func(rd, wr orderedMiddleware) bool { return sameInstance(rd.mw, wr.mw) })
	pair(func(rd, wr orderedMiddleware) bool { return rd.mw.Name() == wr.mw.Name() })
	return pos
}

// sameInstance reports whether a == b, without the panic that == raises for
// a middleware whose type cannot be compared.
func sameInstance(a, b Middleware) bool {
	return reflect.ValueOf(a).Comparable() && reflect.ValueOf(b).Comparable() && a == b
}
