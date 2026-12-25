// Package source reads the three inputs (daily_agg, quotes_bid_ask,
// stock_daily) through one Opener abstraction so the pipeline is identical
// for local files, direct-S3 streaming and download-then-read (spec §4).
package source

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type Opener interface {
	// Open returns a random-access reader for key plus its size.
	Open(ctx context.Context, key string) (io.ReaderAt, int64, func() error, error)
	// List returns all keys under prefix, sorted ascending.
	List(ctx context.Context, prefix string) ([]string, error)
}

type localDir struct{ root string }

func NewLocalDir(root string) Opener { return localDir{root: root} }

func (l localDir) Open(_ context.Context, key string) (io.ReaderAt, int64, func() error, error) {
	f, err := os.Open(filepath.Join(l.root, filepath.FromSlash(key)))
	if err != nil {
		return nil, 0, nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, nil, err
	}
	return f, st.Size(), f.Close, nil
}

func (l localDir) List(_ context.Context, prefix string) ([]string, error) {
	var keys []string
	err := filepath.WalkDir(l.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(l.root, p)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(keys)
	return keys, nil
}
