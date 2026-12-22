package trove_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/xraph/trove"
	"github.com/xraph/trove/driver"
	"github.com/xraph/trove/drivers/memdriver"
	"github.com/xraph/trove/middleware"
	"github.com/xraph/trove/middleware/compress"
	"github.com/xraph/trove/middleware/encrypt"
	"github.com/xraph/trove/middleware/scan"
	"github.com/xraph/trove/middleware/watermark"
)

const orderBucket = "data"

// frame is a byte transform that does not commute with any other: a write
// puts its tag in front, and a read fails unless that tag comes off first.
type frame struct{ tag string }

func (f *frame) Name() string                  { return "frame-" + f.tag }
func (*frame) Direction() middleware.Direction { return middleware.DirectionReadWrite }

func (f *frame) WrapWriter(_ context.Context, w io.WriteCloser, _ string) (io.WriteCloser, error) {
	if _, err := io.WriteString(w, f.tag); err != nil {
		return nil, err
	}
	return w, nil
}

func (f *frame) WrapReader(_ context.Context, r io.ReadCloser, _ *driver.ObjectInfo) (io.ReadCloser, error) {
	got := make([]byte, len(f.tag))
	if _, err := io.ReadFull(r, got); err != nil {
		return nil, err
	}
	if string(got) != f.tag {
		return nil, &frameError{want: f.tag, got: string(got)}
	}
	return r, nil
}

type frameError struct{ want, got string }

func (e *frameError) Error() string { return "frame: want tag " + e.want + ", got " + e.got }

type cleanScanner struct{ seen []byte }

func (s *cleanScanner) Scan(_ context.Context, r io.Reader) (*scan.Result, error) {
	data, err := io.ReadAll(r)
	s.seen = data
	return &scan.Result{Clean: true}, err
}

func newEncrypt(fill byte) *encrypt.Encrypt {
	return encrypt.New(encrypt.WithKeyProvider(encrypt.NewStaticKeyProvider(bytes.Repeat([]byte{fill}, 32))))
}

func openOrdered(t *testing.T, drv driver.Driver, opts ...trove.Option) *trove.Trove {
	t.Helper()
	tr, err := trove.Open(drv, opts...)
	require.NoError(t, err)
	return tr
}

func newBucketDriver(t *testing.T) driver.Driver {
	t.Helper()
	drv := memdriver.New()
	require.NoError(t, drv.CreateBucket(context.Background(), orderBucket))
	return drv
}

func putBytes(t *testing.T, tr *trove.Trove, key string, data []byte, opts ...driver.PutOption) {
	t.Helper()
	_, err := tr.Put(context.Background(), orderBucket, key, bytes.NewReader(data), opts...)
	require.NoError(t, err)
}

func getBytes(t *testing.T, tr *trove.Trove, key string) []byte {
	t.Helper()
	obj, err := tr.Get(context.Background(), orderBucket, key)
	require.NoError(t, err)
	defer obj.Close()
	data, err := io.ReadAll(obj)
	require.NoError(t, err)
	return data
}

// text is 6,000 bytes that zstd shrinks a long way.
func text() []byte { return []byte(strings.Repeat("trove text\n", 546)[:6000]) }

// tinyPNG is a signature and an IHDR chunk, which is all watermark needs,
// padded so that compression has something to do.
func tinyPNG() []byte {
	b := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	b = binary.BigEndian.AppendUint32(b, 13)
	b = append(b, "IHDR"...)
	return append(b, make([]byte, 13+4+2000)...)
}

func TestMiddlewareOrder_RoundTrip(t *testing.T) {
	inData := middleware.ForBuckets(orderBucket)
	elsewhere := middleware.ForBuckets("elsewhere")

	tests := map[string][]trove.Option{
		"compress then encrypt": {
			trove.WithMiddleware(compress.New(), newEncrypt(1)),
		},
		"encrypt then compress": {
			trove.WithMiddleware(newEncrypt(1), compress.New()),
		},
		"three transforms": {
			trove.WithMiddleware(&frame{"A"}, compress.New(), newEncrypt(1)),
		},
		"three transforms that never commute": {
			trove.WithMiddleware(&frame{"A"}, &frame{"BB"}, &frame{"CCC"}),
		},
		"two encryption layers with different keys": {
			trove.WithMiddleware(newEncrypt(1), newEncrypt(2)),
		},
		"priorities against registration order": {
			trove.WithMiddlewareAt(20, newEncrypt(1)),
			trove.WithMiddlewareAt(10, compress.New()),
		},
		"negative, default and positive priorities": {
			trove.WithMiddlewareAt(5, &frame{"C"}),
			trove.WithMiddleware(&frame{"B1"}, &frame{"B2"}),
			trove.WithMiddlewareAt(-5, &frame{"A"}),
		},
		"scoped transforms beside global ones": {
			trove.WithScopedMiddleware(inData, compress.New()),
			trove.WithScopedMiddleware(elsewhere, &frame{"X"}),
			trove.WithMiddleware(newEncrypt(1)),
		},
		"same middleware twice under different scopes": {
			trove.WithScopedMiddleware(elsewhere, newEncrypt(2)),
			trove.WithMiddleware(compress.New()),
			trove.WithScopedMiddleware(inData, newEncrypt(1)),
		},
		"separate write and read lists in the same order": {
			trove.WithWriteMiddleware(compress.New(), newEncrypt(1)),
			trove.WithReadMiddleware(compress.New(), newEncrypt(1)),
		},
		// The way to get a working pair before reads were reversed.
		"separate write and read lists, read list reversed by hand": {
			trove.WithWriteMiddleware(compress.New(), newEncrypt(1)),
			trove.WithReadMiddleware(newEncrypt(1), compress.New()),
		},
		"separate lists registered read first": {
			trove.WithReadMiddleware(&frame{"A"}, &frame{"BB"}),
			trove.WithWriteMiddleware(&frame{"A"}, &frame{"BB"}),
		},
		"one two-way transform and one split in halves": {
			trove.WithWriteMiddleware(&frame{"A"}),
			trove.WithMiddleware(&frame{"BB"}),
			trove.WithReadMiddleware(&frame{"A"}),
		},
		"one instance shared by both lists": func() []trove.Option {
			c, e1, e2 := compress.New(), newEncrypt(1), newEncrypt(2)
			return []trove.Option{
				trove.WithWriteMiddleware(c, e1, e2),
				trove.WithReadMiddleware(c, e1, e2),
			}
		}(),
		"two layers with one name, read list reversed by hand": {
			trove.WithWriteMiddleware(newEncrypt(1), newEncrypt(2)),
			trove.WithReadMiddleware(newEncrypt(2), newEncrypt(1)),
		},
		"separate scoped lists": {
			trove.WithScopedWriteMiddleware(inData, compress.New(), newEncrypt(1)),
			trove.WithScopedReadMiddleware(inData, compress.New(), newEncrypt(1)),
		},
		"write-only scan between transforms": {
			trove.WithMiddleware(compress.New()),
			trove.WithWriteMiddleware(scan.New(scan.WithProvider(&cleanScanner{}))),
			trove.WithMiddleware(newEncrypt(1)),
		},
	}

	for name, opts := range tests {
		t.Run(name, func(t *testing.T) {
			tr := openOrdered(t, newBucketDriver(t), opts...)
			want := text()
			putBytes(t, tr, "notes.txt", want)

			// Twice: the second read takes the cached pipeline.
			for range 2 {
				got := getBytes(t, tr, "notes.txt")
				require.Len(t, got, len(want))
				require.True(t, bytes.Equal(want, got), "content differs")
			}
		})
	}
}

// storedByV184 is what trove v1.8.4 stored for text() through compress and
// encrypt (a key of 32 0x01 bytes), before reads were reversed.
const storedByV184 = "0c0000004c7d80d27195caa740578d1716df29e0a65cea27f55cbc86a557edc8" +
	"51000fe4fc2a181711be4e4552ecd8bc3fb44a966270bf7fe1d09f707a1f52a82b"

func TestMiddlewareOrder_ReadsObjectsStoredBeforeTheFix(t *testing.T) {
	stored, err := hex.DecodeString(storedByV184)
	require.NoError(t, err)

	drv := newBucketDriver(t)
	putBytes(t, openOrdered(t, drv), "old.txt", stored)

	tr := openOrdered(t, drv, trove.WithMiddleware(compress.New(), newEncrypt(1)))
	assert.True(t, bytes.Equal(text(), getBytes(t, tr, "old.txt")), "stored object is not readable")
}

// A store that dodged the bug by registering encrypt first holds objects
// that were only encrypted. Registering compress first reads those too.
func TestMiddlewareOrder_CompressFirstReadsEncryptFirstObjects(t *testing.T) {
	drv := newBucketDriver(t)
	want := text()
	putBytes(t, openOrdered(t, drv, trove.WithMiddleware(newEncrypt(1), compress.New())), "a.txt", want)
	got := getBytes(t, openOrdered(t, drv, trove.WithMiddleware(compress.New(), newEncrypt(1))), "a.txt")
	assert.True(t, bytes.Equal(want, got), "content differs")
}

// A read-only middleware undoes nothing, so reversing the list must not move
// it in front of the transforms it used to follow.
func TestMiddlewareOrder_WatermarkSeesDecodedContent(t *testing.T) {
	mark := func() *watermark.Watermark { return watermark.New(watermark.WithText("licensed-to:acme")) }

	tests := map[string][]trove.Option{
		"after one transform": {
			trove.WithMiddleware(newEncrypt(1)),
			trove.WithReadMiddleware(mark()),
		},
		"after two transforms": {
			trove.WithMiddleware(compress.New(), newEncrypt(1)),
			trove.WithReadMiddleware(mark()),
		},
		"between two transforms": {
			trove.WithMiddleware(newEncrypt(1)),
			trove.WithReadMiddleware(mark()),
			trove.WithMiddleware(compress.New()),
		},
		"by priority": {
			trove.WithMiddlewareAt(100, mark()),
			trove.WithMiddlewareAt(20, newEncrypt(1)),
			trove.WithMiddlewareAt(10, compress.New()),
		},
		"at the end of a separate read list": {
			trove.WithWriteMiddleware(compress.New(), newEncrypt(1)),
			trove.WithReadMiddleware(compress.New(), newEncrypt(1), mark()),
		},
	}

	for name, opts := range tests {
		t.Run(name, func(t *testing.T) {
			tr := openOrdered(t, newBucketDriver(t), opts...)
			// No .png in the key: compress skips that extension.
			putBytes(t, tr, "logo", tinyPNG(), driver.WithContentType("image/png"))
			got := getBytes(t, tr, "logo")
			require.True(t, bytes.HasPrefix(got, tinyPNG()[:8]), "not a PNG: %x", got)
			assert.Contains(t, string(got), "licensed-to:acme")
		})
	}
}

func TestMiddlewareOrder_ScanSeesOriginalContent(t *testing.T) {
	scanner := &cleanScanner{}
	tr := openOrdered(t, newBucketDriver(t),
		trove.WithMiddlewareAt(10, scan.New(scan.WithProvider(scanner))),
		trove.WithMiddlewareAt(20, compress.New(), newEncrypt(1)),
	)
	putBytes(t, tr, "notes.txt", text())
	assert.True(t, bytes.Equal(text(), scanner.seen), "scanner saw transformed content")
	assert.True(t, bytes.Equal(text(), getBytes(t, tr, "notes.txt")), "content differs")
}

// Adding or removing a middleware must drop the cached read pipeline.
func TestMiddlewareOrder_RuntimeRegistration(t *testing.T) {
	tr := openOrdered(t, newBucketDriver(t), trove.WithMiddleware(&frame{"A"}))
	putBytes(t, tr, "k", text())
	require.Equal(t, text(), getBytes(t, tr, "k"))

	tr.UseMiddleware(middleware.Registration{Middleware: &frame{"BB"}})
	putBytes(t, tr, "k", text())
	require.True(t, bytes.Equal(text(), getBytes(t, tr, "k")), "after UseMiddleware")

	tr.RemoveMiddleware("frame-A", nil)
	putBytes(t, tr, "k", text())
	require.True(t, bytes.Equal(text(), getBytes(t, tr, "k")), "after RemoveMiddleware")
}
