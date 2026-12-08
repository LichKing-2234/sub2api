package repository

import (
	"bytes"
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Fork-only (LichKing-2234/sub2api): S3 store for the request archive. It reuses
// the S3 client settings of the database backup store (PutObject only, no
// multipart, so S3-compatible stores such as Aliyun OSS keep working).
type RequestArchiveS3Store struct {
	client *s3.Client
	bucket string
}

// The archive is attached without wire: the store factory registers itself here.
func init() {
	service.RegisterRequestArchiveStoreFactory(NewRequestArchiveStoreFactory())
}

// NewRequestArchiveStoreFactory returns the factory the request archive uses to
// build its S3 client from the resolved configuration.
func NewRequestArchiveStoreFactory() service.RequestArchiveStoreFactory {
	return func(ctx context.Context, cfg *service.BackupS3Config) (service.RequestArchiveObjectStore, error) {
		client, err := newS3Client(ctx, s3ClientParams{
			Endpoint:        cfg.Endpoint,
			Region:          cfg.Region,
			AccessKeyID:     cfg.AccessKeyID,
			SecretAccessKey: cfg.SecretAccessKey,
			ForcePathStyle:  cfg.ForcePathStyle,
		})
		if err != nil {
			return nil, err
		}
		return &RequestArchiveS3Store{client: client, bucket: cfg.Bucket}, nil
	}
}

func (s *RequestArchiveS3Store) PutObject(ctx context.Context, key string, body []byte, contentType string) error {
	size := int64(len(body))
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        &s.bucket,
		Key:           &key,
		Body:          bytes.NewReader(body),
		ContentLength: &size,
		ContentType:   &contentType,
	})
	if err != nil {
		return fmt.Errorf("S3 PutObject: %w", err)
	}
	return nil
}

func (s *RequestArchiveS3Store) ListPrefixes(ctx context.Context, prefix string) ([]string, error) {
	delimiter := "/"
	var out []string
	var token *string
	for {
		res, err := s.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket:            &s.bucket,
			Prefix:            &prefix,
			Delimiter:         &delimiter,
			ContinuationToken: token,
		})
		if err != nil {
			return nil, fmt.Errorf("S3 ListObjectsV2: %w", err)
		}
		for _, cp := range res.CommonPrefixes {
			if cp.Prefix != nil {
				out = append(out, *cp.Prefix)
			}
		}
		if res.IsTruncated == nil || !*res.IsTruncated || res.NextContinuationToken == nil {
			return out, nil
		}
		token = res.NextContinuationToken
	}
}

func (s *RequestArchiveS3Store) ListKeys(ctx context.Context, prefix string) ([]string, error) {
	var out []string
	var token *string
	for {
		res, err := s.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket:            &s.bucket,
			Prefix:            &prefix,
			ContinuationToken: token,
		})
		if err != nil {
			return nil, fmt.Errorf("S3 ListObjectsV2: %w", err)
		}
		for _, obj := range res.Contents {
			if obj.Key != nil {
				out = append(out, *obj.Key)
			}
		}
		if res.IsTruncated == nil || !*res.IsTruncated || res.NextContinuationToken == nil {
			return out, nil
		}
		token = res.NextContinuationToken
	}
}

func (s *RequestArchiveS3Store) DeleteKey(ctx context.Context, key string) error {
	if _, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &s.bucket, Key: &key}); err != nil {
		return fmt.Errorf("S3 DeleteObject: %w", err)
	}
	return nil
}

func (s *RequestArchiveS3Store) HeadBucket(ctx context.Context) error {
	if _, err := s.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &s.bucket}); err != nil {
		return fmt.Errorf("S3 HeadBucket failed: %w", err)
	}
	return nil
}
