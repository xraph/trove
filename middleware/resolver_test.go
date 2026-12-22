package middleware

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/xraph/trove/driver"
)

// testMiddleware implements all middleware interfaces for testing.
type testMiddleware struct {
	name string
	dir  Direction
}

func (m *testMiddleware) Name() string         { return m.name }
func (m *testMiddleware) Direction() Direction { return m.dir }

func (m *testMiddleware) WrapReader(_ context.Context, r io.ReadCloser, _ *driver.ObjectInfo) (io.ReadCloser, error) {
	return r, nil
}

func (m *testMiddleware) WrapWriter(_ context.Context, w io.WriteCloser, _ string) (io.WriteCloser, error) {
	return w, nil
}

func TestResolver_Register(t *testing.T) {
	r := NewResolver()
	assert.Empty(t, r.Registrations())

	r.Register(Registration{
		Middleware: &testMiddleware{name: "test", dir: DirectionReadWrite},
	})
	assert.Len(t, r.Registrations(), 1)
}

func TestResolver_ResolveRead_Empty(t *testing.T) {
	r := NewResolver()
	pipeline := r.ResolveRead(context.Background(), "bucket", "key")
	assert.Empty(t, pipeline)
}

func TestResolver_ResolveRead_DirectionFiltering(t *testing.T) {
	r := NewResolver()

	// Register a write-only middleware.
	r.Register(Registration{
		Middleware: &testMiddleware{name: "write-only", dir: DirectionWrite},
	})

	// Register a read-write middleware.
	r.Register(Registration{
		Middleware: &testMiddleware{name: "readwrite", dir: DirectionReadWrite},
	})

	pipeline := r.ResolveRead(context.Background(), "bucket", "key")
	require.Len(t, pipeline, 1)
	// The readwrite middleware should be in the read pipeline.
}

func TestResolver_ResolveWrite_DirectionFiltering(t *testing.T) {
	r := NewResolver()

	// Register a read-only middleware.
	r.Register(Registration{
		Middleware: &testMiddleware{name: "read-only", dir: DirectionRead},
	})

	// Register a write middleware.
	r.Register(Registration{
		Middleware: &testMiddleware{name: "write", dir: DirectionWrite},
	})

	pipeline := r.ResolveWrite(context.Background(), "bucket", "key")
	require.Len(t, pipeline, 1)
}

func TestResolver_PriorityOrdering(t *testing.T) {
	r := NewResolver()
	ctx := context.Background()

	r.Register(Registration{
		Middleware: &testMiddleware{name: "low", dir: DirectionReadWrite},
		Priority:   50,
	})
	r.Register(Registration{
		Middleware: &testMiddleware{name: "high", dir: DirectionReadWrite},
		Priority:   10,
	})
	r.Register(Registration{
		Middleware: &testMiddleware{name: "mid", dir: DirectionReadWrite},
		Priority:   30,
	})

	pipeline := r.ResolveRead(ctx, "bucket", "key")
	require.Len(t, pipeline, 3)
	// Reads undo writes, so the highest priority value comes first.
	assert.Equal(t, []string{"low", "mid", "high"}, names(pipeline))
}

func TestResolver_StableOrdering(t *testing.T) {
	r := NewResolver()
	ctx := context.Background()

	// Same priority — should maintain registration order.
	r.Register(Registration{
		Middleware: &testMiddleware{name: "first", dir: DirectionReadWrite},
		Priority:   0,
	})
	r.Register(Registration{
		Middleware: &testMiddleware{name: "second", dir: DirectionReadWrite},
		Priority:   0,
	})

	pipeline := r.ResolveWrite(ctx, "bucket", "key")
	require.Len(t, pipeline, 2)
	assert.Equal(t, "first", pipeline[0].(Middleware).Name())
	assert.Equal(t, "second", pipeline[1].(Middleware).Name())
}

func TestResolver_ScopeFiltering(t *testing.T) {
	r := NewResolver()
	ctx := context.Background()

	r.Register(Registration{
		Middleware: &testMiddleware{name: "global", dir: DirectionReadWrite},
		Scope:      ScopeGlobal{},
	})
	r.Register(Registration{
		Middleware: &testMiddleware{name: "docs-only", dir: DirectionReadWrite},
		Scope:      ForBuckets("docs"),
	})

	// Request to "docs" bucket should have both.
	pipeline := r.ResolveRead(ctx, "docs", "key")
	assert.Len(t, pipeline, 2)

	// Request to "images" bucket should only have global.
	pipeline = r.ResolveRead(ctx, "images", "key")
	assert.Len(t, pipeline, 1)
}

func TestResolver_DirectionOverride(t *testing.T) {
	r := NewResolver()
	ctx := context.Background()

	// Register a readwrite middleware but override to read-only.
	r.Register(Registration{
		Middleware: &testMiddleware{name: "override", dir: DirectionReadWrite},
		Direction:  DirectionRead,
	})

	readPipeline := r.ResolveRead(ctx, "bucket", "key")
	assert.Len(t, readPipeline, 1)

	writePipeline := r.ResolveWrite(ctx, "bucket", "key")
	assert.Len(t, writePipeline, 0)
}

func TestResolver_Remove(t *testing.T) {
	r := NewResolver()

	r.Register(Registration{
		Middleware: &testMiddleware{name: "encrypt", dir: DirectionReadWrite},
		Scope:      ScopeGlobal{},
	})
	r.Register(Registration{
		Middleware: &testMiddleware{name: "compress", dir: DirectionReadWrite},
	})

	assert.Len(t, r.Registrations(), 2)

	r.Remove("encrypt", nil)
	assert.Len(t, r.Registrations(), 1)
	assert.Equal(t, "compress", r.Registrations()[0].Middleware.Name())
}

func TestResolver_Remove_ByScope(t *testing.T) {
	r := NewResolver()

	r.Register(Registration{
		Middleware: &testMiddleware{name: "encrypt", dir: DirectionReadWrite},
		Scope:      ForBuckets("docs"),
	})
	r.Register(Registration{
		Middleware: &testMiddleware{name: "encrypt", dir: DirectionReadWrite},
		Scope:      ForBuckets("images"),
	})

	assert.Len(t, r.Registrations(), 2)

	// Remove only the docs-scoped encrypt.
	r.Remove("encrypt", ForBuckets("docs"))
	assert.Len(t, r.Registrations(), 1)
}

func TestResolver_Cache(t *testing.T) {
	r := NewResolver()
	ctx := context.Background()

	r.Register(Registration{
		Middleware: &testMiddleware{name: "test", dir: DirectionReadWrite},
	})

	// First call populates cache.
	p1 := r.ResolveRead(ctx, "bucket", "key")
	require.Len(t, p1, 1)

	// Second call should hit cache.
	p2 := r.ResolveRead(ctx, "bucket", "key")
	require.Len(t, p2, 1)

	// Registering a new middleware invalidates cache.
	r.Register(Registration{
		Middleware: &testMiddleware{name: "test2", dir: DirectionReadWrite},
	})

	p3 := r.ResolveRead(ctx, "bucket", "key")
	require.Len(t, p3, 2)
}

func names(pipeline []ReadMiddleware) []string {
	out := make([]string, len(pipeline))
	for i, m := range pipeline {
		out[i] = m.(Middleware).Name()
	}
	return out
}

func TestResolver_ReadOrder(t *testing.T) {
	both := func(name string, priority int) Registration {
		return Registration{Middleware: &testMiddleware{name: name, dir: DirectionReadWrite}, Priority: priority}
	}
	only := func(name string, dir Direction) Registration {
		return Registration{Middleware: &testMiddleware{name: name, dir: DirectionReadWrite}, Direction: dir}
	}
	r, w := DirectionRead, DirectionWrite

	tests := map[string]struct {
		regs []Registration
		want []string
	}{
		"reverses registration order":        {[]Registration{both("a", 0), both("b", 0), both("c", 0)}, []string{"c", "b", "a"}},
		"reverses priority order":            {[]Registration{both("low", 50), both("high", 10), both("mid", 30)}, []string{"low", "mid", "high"}},
		"read-only last stays last":          {[]Registration{both("a", 0), both("b", 0), only("ro", r)}, []string{"b", "a", "ro"}},
		"read-only first stays first":        {[]Registration{only("ro", r), both("a", 0), both("b", 0)}, []string{"ro", "b", "a"}},
		"read-only follows what preceded it": {[]Registration{both("a", 0), only("ro", r), both("b", 0)}, []string{"b", "a", "ro"}},
		"read-only keep their own order":     {[]Registration{both("a", 0), only("r1", r), only("r2", r)}, []string{"a", "r1", "r2"}},
		"no writers keeps the listed order":  {[]Registration{only("r1", r), only("r2", r)}, []string{"r1", "r2"}},
		"split registrations pair by name":   {[]Registration{only("a", w), only("b", w), only("a", r), only("b", r)}, []string{"b", "a"}},
		"split registrations already undone": {[]Registration{only("a", w), only("b", w), only("b", r), only("a", r)}, []string{"b", "a"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			res := NewResolver()
			for _, reg := range tt.regs {
				res.Register(reg)
			}
			assert.Equal(t, tt.want, names(res.ResolveRead(context.Background(), "b", "k")))
			assert.Equal(t, tt.want, names(res.ResolveRead(context.Background(), "b", "k")), "cached")
		})
	}
}

// uncomparable panics under ==.
type uncomparable struct {
	testMiddleware
	_ []string
}

func (m uncomparable) Name() string         { return m.name }
func (m uncomparable) Direction() Direction { return m.dir }

func (m uncomparable) WrapReader(_ context.Context, r io.ReadCloser, _ *driver.ObjectInfo) (io.ReadCloser, error) {
	return r, nil
}

func (m uncomparable) WrapWriter(_ context.Context, w io.WriteCloser, _ string) (io.WriteCloser, error) {
	return w, nil
}

func TestResolver_ReadOrder_UncomparableMiddleware(t *testing.T) {
	r := NewResolver()
	for _, dir := range []Direction{DirectionWrite, DirectionRead} {
		for _, name := range []string{"a", "b"} {
			r.Register(Registration{Middleware: uncomparable{testMiddleware: testMiddleware{name: name}}, Direction: dir})
		}
	}
	assert.Equal(t, []string{"b", "a"}, names(r.ResolveRead(context.Background(), "b", "k")))
}
