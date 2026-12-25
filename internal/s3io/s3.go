package s3io

import (
	"context"
	"fmt"
	"io"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func NewClient(ctx context.Context, profile, region string) (*s3.Client, error) {
	opts := []func(*config.LoadOptions) error{
		config.WithRegion(region),
	}
	if profile != "" {
		opts = append(opts, config.WithSharedConfigProfile(profile))
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("aws config (profile %q): %w", profile, err)
	}
	return s3.NewFromConfig(cfg), nil
}

func List(ctx context.Context, c *s3.Client, bucket, prefix string) (map[string]int64, error) {
	out := map[string]int64{}
	p := s3.NewListObjectsV2Paginator(c, &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket), Prefix: aws.String(prefix),
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list s3://%s/%s: %w", bucket, prefix, err)
		}
		for _, o := range page.Contents {
			if *o.Size > 0 { // skip directory markers
				out[*o.Key] = *o.Size
			}
		}
	}
	return out, nil
}

// ObjectReaderAt returns a ChunkedReaderAt over ranged GETs of one object.
func ObjectReaderAt(ctx context.Context, c *s3.Client, bucket, key string, size int64) *ChunkedReaderAt {
	fetch := func(start, length int64) ([]byte, error) {
		rng := fmt.Sprintf("bytes=%d-%d", start, start+length-1)
		out, err := c.GetObject(ctx, &s3.GetObjectInput{
			Bucket: aws.String(bucket), Key: aws.String(key), Range: aws.String(rng),
		})
		if err != nil {
			return nil, fmt.Errorf("get s3://%s/%s %s: %w", bucket, key, rng, err)
		}
		defer out.Body.Close()
		return io.ReadAll(out.Body)
	}
	return NewChunkedReaderAt(fetch, size, 1<<23, DefaultMaxChunks)
}
