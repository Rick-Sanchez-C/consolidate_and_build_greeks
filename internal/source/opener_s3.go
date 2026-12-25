package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/s3io"
)

type s3Opener struct {
	client   *s3.Client
	bucket   string
	cacheDir string // "" = stream directly with ranged GETs
	sizes    map[string]int64
}

// NewS3 returns an Opener over an S3 bucket. With cacheDir set (--download),
// each object is downloaded once to cacheDir/<key> and read locally;
// a cached file whose size matches the S3 object is not re-downloaded.
func NewS3(client *s3.Client, bucket, cacheDir string) Opener {
	return &s3Opener{client: client, bucket: bucket, cacheDir: cacheDir,
		sizes: map[string]int64{}}
}

func (o *s3Opener) List(ctx context.Context, prefix string) ([]string, error) {
	m, err := s3io.List(ctx, o.client, o.bucket, prefix)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(m))
	for k, sz := range m {
		keys = append(keys, k)
		o.sizes[k] = sz
	}
	sort.Strings(keys)
	return keys, nil
}

func (o *s3Opener) size(ctx context.Context, key string) (int64, error) {
	if sz, ok := o.sizes[key]; ok {
		return sz, nil
	}
	h, err := o.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(o.bucket), Key: aws.String(key)})
	if err != nil {
		return 0, fmt.Errorf("head s3://%s/%s: %w", o.bucket, key, err)
	}
	o.sizes[key] = *h.ContentLength
	return *h.ContentLength, nil
}

func (o *s3Opener) Open(ctx context.Context, key string) (io.ReaderAt, int64, func() error, error) {
	size, err := o.size(ctx, key)
	if err != nil {
		return nil, 0, nil, err
	}
	if o.cacheDir == "" {
		r := s3io.ObjectReaderAt(ctx, o.client, o.bucket, key, size)
		return r, size, func() error { return nil }, nil
	}
	local := filepath.Join(o.cacheDir, filepath.FromSlash(key))
	if st, err := os.Stat(local); err == nil && st.Size() == size {
		// cached
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, 0, nil, err
	} else if err := o.download(ctx, key, local); err != nil {
		return nil, 0, nil, err
	}
	f, err := os.Open(local)
	if err != nil {
		return nil, 0, nil, err
	}
	return f, size, f.Close, nil
}

func (o *s3Opener) download(ctx context.Context, key, local string) error {
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		return err
	}
	out, err := o.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(o.bucket), Key: aws.String(key)})
	if err != nil {
		return fmt.Errorf("download s3://%s/%s: %w", o.bucket, key, err)
	}
	defer out.Body.Close()
	tmp := local + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, out.Body); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, local)
}
