// Package s3io adapts S3 objects to the io.ReaderAt interface parquet-go
// needs, using ranged GETs so footers and pages can be read without
// downloading whole objects (spec §4).
package s3io

import (
	"container/list"
	"fmt"
	"io"
	"sync"
)

// FetchFunc reads length bytes starting at start. It may return fewer bytes
// only at the end of the object.
type FetchFunc func(start, length int64) ([]byte, error)

// DefaultMaxChunks is the default number of 8 MiB-aligned chunks kept per
// reader, used when NewChunkedReaderAt is given maxChunks <= 0.
//
// At the default 8 MiB chunk size this caps one reader at 64 * 8 MiB = 512
// MiB. That was chosen against this dataset's shape: column chunks average
// ~6.6 MB and a row group is ~178 MB compressed, so 512 MiB comfortably
// holds a full row group's worth of chunks for a projection of several
// columns with room to spare for the interleaving parquet-go does across
// row groups. On a 64 GB instance running several readers at once (e.g. one
// per file being consolidated), a handful of readers at 512 MiB each is a
// small fraction of memory, while still being large enough that the working
// set of a column-projected read doesn't thrash the cache the way the old
// single 8 MiB window did.
const DefaultMaxChunks = 64

// Measured amplification (bytes fetched / bytes requested), for context on
// what this cache does and does not buy:
//
//   - TestChunkedReaderAt_AmplificationRatio (synthetic, repeat-access):
//     1.10x. That test revisits the same offsets in a loop, which is exactly
//     what an LRU cache rewards. It is a regression guard against the old
//     thrashing bug (pre-fix: 64.00x on the same pattern), not a production
//     prediction - treat 1.10x as "the cache stops re-fetching," not as
//     "this is what the instance will see."
//   - Real object, s3://<data-bucket>/daily_greeks/2025_final.parquet,
//     nine-column carry projection, row group 0: 60.0 MB of columns wanted,
//     134.2 MB actually downloaded, 2.24x. (That figure is itself a slight
//     overstatement: the measuring loop read 6,119,424 rows against the row
//     group's 6,117,552, so it touched a little of the next row group too.)
//
// The real access pattern reads each column chunk once, so there is no
// thrashing left to fix - once that's gone, what remains is granularity:
// column chunks here average ~6.6 MB and don't fall on 8 MiB boundaries, so
// fetching one drags in one or two aligned chunks beyond its own bytes. Nine
// columns at roughly 15 MB apiece is the 134 MB measured above. This
// residual cost is inherent to fixed-size aligned chunking, not something
// the cache (or a bigger DefaultMaxChunks) fixes.
//
// The 2.24x residual is specific to the carry pre-pass, which projects 9 of
// 27 columns. The main rebuild reads all 27 columns, so the same granularity
// overhead wastes almost nothing there - it downloads close to the whole
// object either way.

// chunk is one aligned, cached window of the object.
type chunk struct {
	start int64
	data  []byte
}

// ChunkedReaderAt implements io.ReaderAt over ranged fetches of an S3 (or
// S3-like) object, keeping a bounded LRU cache of fixed-size, boundary
// aligned chunks. Alignment means the chunk covering any offset o is always
// [floor(o/chunkSize)*chunkSize, ...), so two reads that land in the same
// chunk - even at different offsets - share one fetch. Without that
// alignment a cache buys almost nothing, because entries are keyed by
// whatever offset happened to be requested and are never reused.
type ChunkedReaderAt struct {
	fetch     FetchFunc
	size      int64
	chunkSize int64
	maxChunks int

	mu    sync.Mutex
	cache map[int64]*list.Element // chunkStart -> element in lru
	lru   *list.List              // front = most recently used
}

// NewChunkedReaderAt returns a ChunkedReaderAt that fetches size bytes in
// chunkSize-aligned windows (chunkSize <= 0 defaults to 8 MiB), keeping at
// most maxChunks of them cached with least-recently-used eviction
// (maxChunks <= 0 defaults to DefaultMaxChunks).
func NewChunkedReaderAt(fetch FetchFunc, size, chunkSize int64, maxChunks int) *ChunkedReaderAt {
	if chunkSize < 1 {
		chunkSize = 1 << 23 // 8 MiB
	}
	if maxChunks < 1 {
		maxChunks = DefaultMaxChunks
	}
	return &ChunkedReaderAt{
		fetch:     fetch,
		size:      size,
		chunkSize: chunkSize,
		maxChunks: maxChunks,
		cache:     make(map[int64]*list.Element),
		lru:       list.New(),
	}
}

func (r *ChunkedReaderAt) Size() int64 { return r.size }

func (r *ChunkedReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= r.size {
		return 0, io.EOF
	}
	want := int64(len(p))
	if off+want > r.size {
		want = r.size - off
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	var n int64
	cur := off
	for n < want {
		chunkStart := (cur / r.chunkSize) * r.chunkSize
		c, err := r.getChunkLocked(chunkStart)
		if err != nil {
			return int(n), err
		}
		offInChunk := cur - chunkStart
		if offInChunk >= int64(len(c.data)) {
			// The object ended inside what should have been this chunk's
			// range; nothing more to copy.
			break
		}
		copied := int64(copy(p[n:want], c.data[offInChunk:]))
		if copied == 0 {
			break
		}
		n += copied
		cur += copied
	}

	if n < want {
		return int(n), fmt.Errorf("s3io: short read at %d: got %d bytes, need %d", off, n, want)
	}
	if int64(len(p)) > want {
		return int(n), io.EOF
	}
	return int(n), nil
}

// getChunkLocked returns the cached chunk starting at chunkStart, fetching
// and inserting it if absent, and marks it most-recently-used. Callers must
// hold r.mu.
func (r *ChunkedReaderAt) getChunkLocked(chunkStart int64) (*chunk, error) {
	if elem, ok := r.cache[chunkStart]; ok {
		r.lru.MoveToFront(elem)
		return elem.Value.(*chunk), nil
	}

	length := r.chunkSize
	if chunkStart+length > r.size {
		length = r.size - chunkStart
	}
	buf, err := r.fetch(chunkStart, length)
	if err != nil {
		return nil, err
	}

	c := &chunk{start: chunkStart, data: buf}
	elem := r.lru.PushFront(c)
	r.cache[chunkStart] = elem

	for len(r.cache) > r.maxChunks {
		back := r.lru.Back()
		if back == nil {
			break
		}
		r.lru.Remove(back)
		delete(r.cache, back.Value.(*chunk).start)
	}

	return c, nil
}

// cacheLen reports the number of chunks currently cached. Test-only helper.
func (r *ChunkedReaderAt) cacheLen() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.cache)
}
