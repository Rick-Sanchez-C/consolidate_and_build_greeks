package s3io

import (
	"bytes"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
)

func TestChunkedReaderAt(t *testing.T) {
	data := make([]byte, 1000)
	for i := range data {
		data[i] = byte(i % 251)
	}
	var calls atomic.Int64
	fetch := func(start, length int64) ([]byte, error) {
		calls.Add(1)
		end := start + length
		if end > int64(len(data)) {
			end = int64(len(data))
		}
		return data[start:end], nil
	}
	r := NewChunkedReaderAt(fetch, int64(len(data)), 256, 0)
	if r.Size() != 1000 {
		t.Fatalf("Size = %d", r.Size())
	}
	// two small reads inside one chunk -> one fetch
	p := make([]byte, 10)
	if n, err := r.ReadAt(p, 0); n != 10 || err != nil {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if !bytes.Equal(p, data[:10]) {
		t.Fatal("bad data")
	}
	if _, err := r.ReadAt(p, 100); err != nil {
		t.Fatal(err)
	}
	if c := calls.Load(); c != 1 {
		t.Fatalf("fetch calls = %d, want 1", c)
	}
	// read at end of file: partial with io.EOF semantics of ReaderAt
	p = make([]byte, 50)
	n, err := r.ReadAt(p, 980)
	if n != 20 {
		t.Fatalf("n = %d", n)
	}
	if err == nil {
		t.Fatal("want io.EOF at end")
	}
	if !bytes.Equal(p[:20], data[980:]) {
		t.Fatal("bad tail data")
	}
	// read larger than chunk size must still return it all
	big := make([]byte, 600)
	if n, err := r.ReadAt(big, 100); n != 600 || err != nil {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if !bytes.Equal(big, data[100:700]) {
		t.Fatal("bad big data")
	}
}

// TestChunkedReaderAt_SameChunkTwoDistinctReads proves alignment is real:
// two reads at different, non-identical offsets that fall inside the same
// aligned chunk must be served by exactly one fetch. The old "window starts
// at the exact requested offset" implementation fails this, because the
// second read's offset differs from the first, evicting and re-fetching
// overlapping bytes under a new start.
func TestChunkedReaderAt_SameChunkTwoDistinctReads(t *testing.T) {
	data := make([]byte, 1000)
	var calls atomic.Int64
	fetch := func(start, length int64) ([]byte, error) {
		calls.Add(1)
		end := start + length
		if end > int64(len(data)) {
			end = int64(len(data))
		}
		return data[start:end], nil
	}
	r := NewChunkedReaderAt(fetch, int64(len(data)), 256, 0)
	p := make([]byte, 8)
	if _, err := r.ReadAt(p, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadAt(p, 200); err != nil { // same chunk [0,256), different offset
		t.Fatal(err)
	}
	if c := calls.Load(); c != 1 {
		t.Fatalf("fetch calls = %d, want 1 (alignment should make both reads share the chunk)", c)
	}
}

// TestChunkedReaderAt_AmplificationRatio is the test that decides whether the
// fix worked. It imitates how parquet-go decodes a column-projected row
// group: it round-robins page-sized reads across several columns whose data
// sits far apart in the file, advancing each column's read position a page
// at a time. That interleaving is exactly what makes a single unaligned
// window thrash - by the time a column comes back around, its window has
// long since been evicted by every other column visited in between.
//
// It counts bytes fetched vs bytes requested and asserts the ratio stays
// close to 1 for a working set that fits the cache: fetched bytes should be
// dominated by the column data actually consumed, not by repeated re-fetches
// of the same ranges.
func TestChunkedReaderAt_AmplificationRatio(t *testing.T) {
	const (
		numCols     = 9         // projected columns
		colSpacing  = 5 << 20   // columns sit 5 MiB apart in the file
		colDataSize = 700 << 10 // ~700 KiB of data per column (order of a real column chunk)
		pageSize    = 4096      // one decode read
		readerChunk = 256 << 10 // reader's aligned chunk size for this test
		cacheChunks = 64        // DefaultMaxChunks
	)
	objectSize := int64(numCols*colSpacing + colDataSize + readerChunk)
	pagesPerCol := colDataSize / pageSize

	var bytesFetched int64
	fetch := func(start, length int64) ([]byte, error) {
		bytesFetched += length
		end := start + length
		if end > objectSize {
			end = objectSize
		}
		if end < start {
			end = start
		}
		return make([]byte, end-start), nil
	}

	r := NewChunkedReaderAt(fetch, objectSize, readerChunk, cacheChunks)

	var bytesRequested int64
	p := make([]byte, pageSize)
	// Round-robin: one page from each column per iteration, advancing
	// through each column's data in order - the interleaved-but-monotonic
	// pattern a column-projected parquet decode produces.
	for page := 0; page < pagesPerCol; page++ {
		for col := 0; col < numCols; col++ {
			off := int64(col*colSpacing + page*pageSize)
			n, err := r.ReadAt(p, off)
			if err != nil {
				t.Fatalf("ReadAt(%d): %v", off, err)
			}
			bytesRequested += int64(n)
		}
	}

	ratio := float64(bytesFetched) / float64(bytesRequested)
	t.Logf("bytes requested=%d bytes fetched=%d amplification ratio=%.2f", bytesRequested, bytesFetched, ratio)
	if ratio > 1.5 {
		t.Fatalf("amplification ratio = %.2f, want close to 1 (working set of %d columns fits the %d-chunk cache)", ratio, numCols, cacheChunks)
	}
}

// TestChunkedReaderAt_SpansChunkBoundary proves a read straddling two chunks
// is assembled from both rather than served by a one-off oversized window.
func TestChunkedReaderAt_SpansChunkBoundary(t *testing.T) {
	data := make([]byte, 1000)
	for i := range data {
		data[i] = byte(i % 251)
	}
	var starts []int64
	fetch := func(start, length int64) ([]byte, error) {
		starts = append(starts, start)
		end := start + length
		if end > int64(len(data)) {
			end = int64(len(data))
		}
		return data[start:end], nil
	}
	r := NewChunkedReaderAt(fetch, int64(len(data)), 256, 0)
	p := make([]byte, 20)
	// [246,266) straddles the chunk boundary at 256
	if n, err := r.ReadAt(p, 246); n != 20 || err != nil {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if !bytes.Equal(p, data[246:266]) {
		t.Fatal("bad boundary-spanning data")
	}
	if len(starts) != 2 || starts[0] != 0 || starts[1] != 256 {
		t.Fatalf("expected fetches at aligned starts [0 256], got %v", starts)
	}
}

// TestChunkedReaderAt_LargerThanChunk proves a read bigger than the chunk
// size still works, assembling multiple chunks.
func TestChunkedReaderAt_LargerThanChunk(t *testing.T) {
	data := make([]byte, 2000)
	for i := range data {
		data[i] = byte(i % 251)
	}
	fetch := func(start, length int64) ([]byte, error) {
		end := start + length
		if end > int64(len(data)) {
			end = int64(len(data))
		}
		return data[start:end], nil
	}
	r := NewChunkedReaderAt(fetch, int64(len(data)), 256, 4)
	big := make([]byte, 1000)
	if n, err := r.ReadAt(big, 100); n != 1000 || err != nil {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if !bytes.Equal(big, data[100:1100]) {
		t.Fatal("bad large read")
	}
}

// TestChunkedReaderAt_EndOfObject proves a read at the very end of the
// object returns the correct partial bytes and io.EOF.
func TestChunkedReaderAt_EndOfObject(t *testing.T) {
	data := make([]byte, 100)
	for i := range data {
		data[i] = byte(i)
	}
	fetch := func(start, length int64) ([]byte, error) {
		end := start + length
		if end > int64(len(data)) {
			end = int64(len(data))
		}
		return data[start:end], nil
	}
	r := NewChunkedReaderAt(fetch, int64(len(data)), 64, 0)
	p := make([]byte, 30)
	n, err := r.ReadAt(p, 90)
	if n != 10 {
		t.Fatalf("n = %d, want 10", n)
	}
	if !errors.Is(err, io.EOF) {
		t.Fatalf("err = %v, want io.EOF", err)
	}
	if !bytes.Equal(p[:10], data[90:]) {
		t.Fatal("bad tail data")
	}
}

// TestChunkedReaderAt_OffsetBeyondEnd proves an offset at or past the
// object's size returns io.EOF immediately, without calling fetch.
func TestChunkedReaderAt_OffsetBeyondEnd(t *testing.T) {
	fetch := func(start, length int64) ([]byte, error) {
		t.Fatal("fetch should not be called for an out-of-range offset")
		return nil, nil
	}
	r := NewChunkedReaderAt(fetch, 100, 64, 0)
	p := make([]byte, 10)
	if _, err := r.ReadAt(p, 100); !errors.Is(err, io.EOF) {
		t.Fatalf("err = %v, want io.EOF", err)
	}
	if _, err := r.ReadAt(p, 1000); !errors.Is(err, io.EOF) {
		t.Fatalf("err = %v, want io.EOF", err)
	}
}

// TestChunkedReaderAt_FetchError proves a fetch error propagates to the
// caller instead of being swallowed.
func TestChunkedReaderAt_FetchError(t *testing.T) {
	wantErr := errors.New("boom")
	fetch := func(start, length int64) ([]byte, error) {
		return nil, wantErr
	}
	r := NewChunkedReaderAt(fetch, 1000, 64, 0)
	p := make([]byte, 10)
	_, err := r.ReadAt(p, 0)
	if !errors.Is(err, wantErr) {
		t.Fatalf("err = %v, want %v", err, wantErr)
	}
}

// TestChunkedReaderAt_EvictionBounded proves the cache is bounded: reading
// far more distinct chunks than the cache holds does not grow memory
// unboundedly, and previously-evicted chunks are simply re-fetched (graceful
// degradation, not failure) when revisited.
func TestChunkedReaderAt_EvictionBounded(t *testing.T) {
	const chunkSize = 64
	const maxChunks = 4
	size := int64(chunkSize * 100) // 100 distinct chunks, cache holds 4
	var calls atomic.Int64
	fetch := func(start, length int64) ([]byte, error) {
		calls.Add(1)
		end := start + length
		if end > size {
			end = size
		}
		return make([]byte, end-start), nil
	}
	r := NewChunkedReaderAt(fetch, size, chunkSize, maxChunks)
	p := make([]byte, 8)
	// Touch 20 distinct chunks, far more than the cache holds.
	for i := int64(0); i < 20; i++ {
		if _, err := r.ReadAt(p, i*chunkSize); err != nil {
			t.Fatalf("ReadAt(%d): %v", i*chunkSize, err)
		}
	}
	if got := r.cacheLen(); got > maxChunks {
		t.Fatalf("cache holds %d entries, want <= %d", got, maxChunks)
	}
	// Revisiting an evicted chunk must still work (re-fetch), not fail.
	if _, err := r.ReadAt(p, 0); err != nil {
		t.Fatalf("re-read of evicted chunk failed: %v", err)
	}
	if calls.Load() < 20 {
		t.Fatalf("expected re-fetches beyond cache capacity, got only %d calls", calls.Load())
	}
}

// TestChunkedReaderAt_ConcurrentUse proves the reader stays safe for
// concurrent callers, as the pre-fix single-window type was. Run with -race
// to catch data races in the cache/LRU bookkeeping.
func TestChunkedReaderAt_ConcurrentUse(t *testing.T) {
	const size = int64(1 << 20) // 1 MiB
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i)
	}
	fetch := func(start, length int64) ([]byte, error) {
		end := start + length
		if end > size {
			end = size
		}
		return data[start:end], nil
	}
	r := NewChunkedReaderAt(fetch, size, 4096, 8)

	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(seed int) {
			defer wg.Done()
			p := make([]byte, 64)
			for i := 0; i < 200; i++ {
				off := int64((seed*97 + i*131) % int(size-64))
				n, err := r.ReadAt(p, off)
				if err != nil || n != len(p) {
					t.Errorf("ReadAt(%d): n=%d err=%v", off, n, err)
					return
				}
				if !bytes.Equal(p, data[off:off+64]) {
					t.Errorf("ReadAt(%d): wrong data", off)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}
