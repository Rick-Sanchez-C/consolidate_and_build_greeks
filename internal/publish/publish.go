// Package publish gives the driver one thing to hand a closed part, a
// checkpoint, or a manifest to, regardless of whether the run's destination
// is a bucket or a local directory (spec section 5).
//
// GetJSON returns (false, nil) when the key is absent. That is the normal
// case on a first run, which has no checkpoint yet, and treating it as a
// failure would make every fresh run look broken.
package publish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// Uploader is what the driver calls to move a closed part, a checkpoint
// record, or a manifest to the run's destination.
type Uploader interface {
	// Upload copies the local file at localPath to key.
	Upload(ctx context.Context, key, localPath string) error
	// PutJSON marshals v and writes it to key.
	PutJSON(ctx context.Context, key string, v any) error
	// GetJSON reads key and unmarshals it into v. It returns (false, nil),
	// not an error, when key does not exist.
	GetJSON(ctx context.Context, key string, v any) (bool, error)
}

// s3Uploader is the Uploader backed by an S3 bucket.
type s3Uploader struct {
	client *s3.Client
	bucket string
}

// NewS3 returns an Uploader that reads and writes objects in bucket. client
// is expected to already be configured (profile, region) via
// internal/s3io.NewClient.
func NewS3(client *s3.Client, bucket string) Uploader {
	return &s3Uploader{client: client, bucket: bucket}
}

func (u *s3Uploader) Upload(ctx context.Context, key, localPath string) error {
	f, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open %s: %w", localPath, err)
	}
	defer f.Close()

	_, err = u.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(u.bucket),
		Key:    aws.String(key),
		Body:   f,
	})
	if err != nil {
		return fmt.Errorf("put s3://%s/%s: %w", u.bucket, key, err)
	}
	return nil
}

func (u *s3Uploader) PutJSON(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", key, err)
	}
	_, err = u.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(u.bucket),
		Key:    aws.String(key),
		Body:   bytes.NewReader(b),
	})
	if err != nil {
		return fmt.Errorf("put s3://%s/%s: %w", u.bucket, key, err)
	}
	return nil
}

func (u *s3Uploader) GetJSON(ctx context.Context, key string, v any) (bool, error) {
	out, err := u.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(u.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		var nsk *types.NoSuchKey
		if errors.As(err, &nsk) {
			return false, nil
		}
		return false, fmt.Errorf("get s3://%s/%s: %w", u.bucket, key, err)
	}
	defer out.Body.Close()

	if err := json.NewDecoder(out.Body).Decode(v); err != nil {
		return false, fmt.Errorf("decode s3://%s/%s: %w", u.bucket, key, err)
	}
	return true, nil
}

// localDir is the Uploader backed by a directory on the local filesystem, for
// tests and for runs that write to a directory rather than a bucket.
type localDir struct {
	root string
}

// NewLocalDir returns an Uploader that writes into and reads from root,
// creating directories as needed.
func NewLocalDir(root string) Uploader {
	return &localDir{root: root}
}

// path maps a "/"-separated key to a filesystem path under root, using the
// platform separator for the local directory tree. It rejects a key that
// would resolve outside root (for example a key containing a ".." segment,
// however encoded): the package guarantees no restriction on what a key
// contains, so a caller-supplied string must not be trusted to stay inside
// the directory it is being turned into a path under.
func (u *localDir) path(key string) (string, error) {
	dst := filepath.Join(u.root, filepath.FromSlash(key))
	rel, err := filepath.Rel(u.root, dst)
	if err != nil {
		return "", fmt.Errorf("resolve key %q under %s: %w", key, u.root, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("key %q escapes root %s", key, u.root)
	}
	return dst, nil
}

func (u *localDir) Upload(ctx context.Context, key, localPath string) error {
	dst, err := u.path(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("mkdir for %s: %w", key, err)
	}

	src, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open %s: %w", localPath, err)
	}
	defer src.Close()

	out, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("create %s: %w", dst, err)
	}
	defer out.Close()

	if _, err := io.Copy(out, src); err != nil {
		return fmt.Errorf("copy to %s: %w", dst, err)
	}
	return nil
}

func (u *localDir) PutJSON(ctx context.Context, key string, v any) error {
	dst, err := u.path(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("mkdir for %s: %w", key, err)
	}

	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal %s: %w", key, err)
	}
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", dst, err)
	}
	return nil
}

func (u *localDir) GetJSON(ctx context.Context, key string, v any) (bool, error) {
	p, err := u.path(key)
	if err != nil {
		return false, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("read %s: %w", key, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return false, fmt.Errorf("unmarshal %s: %w", key, err)
	}
	return true, nil
}
