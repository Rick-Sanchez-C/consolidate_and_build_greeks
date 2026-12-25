// Package writer emits the partitioned output of spec section 4.1: one
// directory per month of the trade date, parquet parts of a target size, and
// row groups of a bounded row count so a date filter prunes by partition and
// an ML loader can parallelise over files.
//
// The input this replaces is one parquet per year with row groups spanning
// January to December, so no date filter can prune anything and a
// walk-forward split has to read the whole file. Partitioning by month of
// the trade date, and keeping row groups small, is what makes both cheap.
//
// Each completed part is recorded in a manifest, and reported through
// Config.OnPartClosed as soon as it closes so the caller can upload it
// immediately rather than waiting for the whole year to finish. A restart is
// given, per month, which part index to continue at; skipping the rows an
// earlier run already wrote is the input's job, not the writer's (spec
// section 5).
package writer

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/parquet-go/parquet-go"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/dates"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
)

type Config struct {
	Root         string // local directory or mounted prefix root
	Year         int
	TargetBytes  int64       // rotate a part once it exceeds this compressed size
	RowGroupRows int         // flush a row group every this many rows
	Resume       map[int]int // next free part index per month

	// OnPartClosed is called after a part has been closed and found
	// non-empty, before it is recorded in the manifest. An error from it
	// aborts the write that triggered it.
	OnPartClosed func(p Part, localPath string) error
}

type Part struct {
	Key   string `json:"key"`
	Rows  int64  `json:"rows"`
	Bytes int64  `json:"bytes"`
}

type Manifest struct {
	Year  int    `json:"year"`
	Rows  int64  `json:"rows"`
	Parts []Part `json:"parts"`
}

type monthWriter struct {
	month    int
	partIdx  int
	file     *os.File
	pw       *parquet.GenericWriter[model.V2Row]
	key      string
	rows     int64
	buffered int
}

type W struct {
	cfg    Config
	months map[int]*monthWriter
	// nextIdx is the part index to use next time a month with no currently
	// open part is written to, seeded from cfg.Resume and advanced every
	// time a part for that month closes (rotation, Checkpoint, or Close).
	// It is what lets a month reopen at the right index after a checkpoint,
	// rather than reusing the index it started this run at.
	nextIdx map[int]int
	parts   []Part
	rows    int64
}

func New(cfg Config) *W {
	if cfg.RowGroupRows <= 0 {
		cfg.RowGroupRows = 1_000_000
	}
	if cfg.TargetBytes <= 0 {
		cfg.TargetBytes = 256 << 20
	}
	nextIdx := make(map[int]int, len(cfg.Resume))
	for m, idx := range cfg.Resume {
		nextIdx[m] = idx
	}
	return &W{cfg: cfg, months: map[int]*monthWriter{}, nextIdx: nextIdx}
}

func (w *W) key(month, part int) string {
	return fmt.Sprintf("year=%d/month=%02d/part-%03d.parquet", w.cfg.Year, month, part)
}

func (w *W) open(month, part int) (*monthWriter, error) {
	key := w.key(month, part)
	path := filepath.Join(w.cfg.Root, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	// Rotation observes the on-disk file size after a Flush. parquet-go
	// buffers writer output through a bufio.Writer (32KiB by default) that
	// only reaches the file once full, so a small row group's Flush would
	// not otherwise be visible to os.File.Stat. Disabling that buffer makes
	// Flush's effect on disk size immediate.
	return &monthWriter{month: month, partIdx: part, file: f, key: key,
		pw: parquet.NewGenericWriter[model.V2Row](f, parquet.WriteBufferSize(0))}, nil
}

// Write routes every row to the partition of its trade date.
//
// If any step fails partway through, every part still open at that point is
// given a best-effort Close before the error is returned. Without that, an
// aborted run would leave an already-started part with no footer — a
// malformed parquet file sitting in the output prefix for a reader to trip
// over later, even though the failure had nothing to do with that part.
func (w *W) Write(rows []model.V2Row) error {
	for i := range rows {
		t := dates.ToTime(rows[i].Date)
		if t.Year() != w.cfg.Year {
			return w.abort(fmt.Errorf("writer for %d got a row dated %s", w.cfg.Year, dates.ToISO(rows[i].Date)))
		}
		month := int(t.Month())
		mw := w.months[month]
		if mw == nil {
			var err error
			if mw, err = w.open(month, w.nextIdx[month]); err != nil {
				return w.abort(err)
			}
			w.nextIdx[month] = mw.partIdx + 1
			w.months[month] = mw
		}
		if _, err := mw.pw.Write(rows[i : i+1]); err != nil {
			return w.abort(err)
		}
		mw.rows++
		mw.buffered++
		w.rows++
		if mw.buffered >= w.cfg.RowGroupRows {
			if err := mw.pw.Flush(); err != nil {
				return w.abort(err)
			}
			mw.buffered = 0
			st, err := mw.file.Stat()
			if err != nil {
				return w.abort(err)
			}
			if st.Size() >= w.cfg.TargetBytes {
				if err := w.rotate(mw); err != nil {
					return w.abort(err)
				}
			}
		}
	}
	return nil
}

// abort is called when Write cannot continue. It makes a best-effort attempt
// to close every part still open — ignoring whatever those closes return, so
// a close failure never masks the error that actually caused the abort — and
// returns err unchanged.
func (w *W) abort(err error) error {
	for _, mw := range w.months {
		mw.pw.Close()
		mw.file.Close()
	}
	return err
}

// rotate closes the current part of a month and opens the next index.
func (w *W) rotate(mw *monthWriter) error {
	month, next := mw.month, mw.partIdx+1
	if err := w.finish(mw); err != nil {
		return err
	}
	nw, err := w.open(month, next)
	if err != nil {
		return err
	}
	w.months[month] = nw
	w.nextIdx[month] = next + 1
	return nil
}

func (w *W) finish(mw *monthWriter) error {
	if err := mw.pw.Close(); err != nil {
		mw.file.Close()
		return err
	}
	st, err := mw.file.Stat()
	if err != nil {
		mw.file.Close()
		return err
	}
	if err := mw.file.Close(); err != nil {
		return err
	}
	if mw.rows == 0 {
		// An opened-but-unused part would be an empty file in the dataset,
		// and there is nothing to upload, so the callback does not fire.
		return os.Remove(filepath.Join(w.cfg.Root, filepath.FromSlash(mw.key)))
	}
	p := Part{Key: mw.key, Rows: mw.rows, Bytes: st.Size()}
	if w.cfg.OnPartClosed != nil {
		if err := w.cfg.OnPartClosed(p, filepath.Join(w.cfg.Root, filepath.FromSlash(mw.key))); err != nil {
			return err
		}
	}
	w.parts = append(w.parts, p)
	return nil
}

// Checkpoint closes every currently open month part, in sorted order, firing
// OnPartClosed for each. The writer remains usable afterwards: a month
// written to again opens a fresh part at the next index rather than
// reopening or overwriting the one just closed.
//
// A writer with nothing open is a no-op: it fires no callback and returns no
// error.
//
// A month is retired from the open set — and its next index advanced — before
// it is finished, so that a finish error never leaves an already-closed
// handle in w.months for a later Checkpoint or Close to finish a second time.
// The index advances on the failure path too, which is the conservative
// direction: it can leave a gap in the part numbering, never a reused index.
func (w *W) Checkpoint() error {
	months := make([]int, 0, len(w.months))
	for m := range w.months {
		months = append(months, m)
	}
	sort.Ints(months)
	for _, m := range months {
		mw := w.months[m]
		delete(w.months, m)
		w.nextIdx[m] = mw.partIdx + 1
		if err := w.finish(mw); err != nil {
			return err
		}
	}
	return nil
}

// Close finishes every open part and returns the manifest.
//
// If finishing one month fails, the rest are still finished — one bad month
// must not leave every other month's part unclosed and footerless — and the
// first error encountered is returned.
func (w *W) Close() (Manifest, error) {
	months := make([]int, 0, len(w.months))
	for m := range w.months {
		months = append(months, m)
	}
	sort.Ints(months)
	var firstErr error
	for _, m := range months {
		if err := w.finish(w.months[m]); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return Manifest{}, firstErr
	}
	var total int64
	for _, p := range w.parts {
		total += p.Rows
	}
	return Manifest{Year: w.cfg.Year, Rows: total, Parts: w.parts}, nil
}
