package recording

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/minio-go/v7/pkg/lifecycle"
)

// MinIOOptions are the connection settings; they come from the environment.
type MinIOOptions struct {
	Endpoint  string
	Port      int
	UseSSL    bool
	AccessKey string
	SecretKey string
}

const lifecycleRuleID = "expire-recordings"

// MinIOStore keeps recordings in one bucket of a MinIO (S3) server.
type MinIOStore struct {
	client        *minio.Client
	bucket        string
	retentionDays int
	log           *slog.Logger
}

// NewMinIOStore does not connect; the first Ensure does.
func NewMinIOStore(o MinIOOptions, bucket string, retentionDays int, log *slog.Logger) (*MinIOStore, error) {
	client, err := minio.New(net.JoinHostPort(o.Endpoint, strconv.Itoa(o.Port)), &minio.Options{
		Creds:  credentials.NewStaticV4(o.AccessKey, o.SecretKey, ""),
		Secure: o.UseSSL,
	})
	if err != nil {
		return nil, fmt.Errorf("minio client: %w", err)
	}
	return &MinIOStore{client: client, bucket: bucket, retentionDays: retentionDays, log: log}, nil
}

// Ensure creates the bucket when it is missing and sets the retention rule.
// A new bucket is private: no access policy is ever set here, so objects can
// be read only with credentials. The rule replaces any lifecycle configuration
// on the bucket; the bucket belongs to this service.
func (s *MinIOStore) Ensure(ctx context.Context) error {
	exists, err := s.client.BucketExists(ctx, s.bucket)
	if err != nil {
		return fmt.Errorf("bucket %s: %w", s.bucket, err)
	}
	if !exists {
		if err := s.client.MakeBucket(ctx, s.bucket, minio.MakeBucketOptions{}); err != nil {
			code := minio.ToErrorResponse(err).Code
			if code != "BucketAlreadyOwnedByYou" && code != "BucketAlreadyExists" {
				return fmt.Errorf("create bucket %s: %w", s.bucket, err)
			}
		} else {
			s.log.Info("recording bucket created", "bucket", s.bucket)
		}
	} else if policy, err := s.client.GetBucketPolicy(ctx, s.bucket); err == nil && policy != "" {
		// Someone gave the bucket an access policy. Not ours to remove, but worth saying.
		s.log.Warn("recording bucket has an access policy; check that it is not public", "bucket", s.bucket)
	}

	cfg := lifecycle.NewConfiguration()
	cfg.Rules = []lifecycle.Rule{{
		ID:         lifecycleRuleID,
		Status:     "Enabled",
		Expiration: lifecycle.Expiration{Days: lifecycle.ExpirationDays(s.retentionDays)},
		// Parts of an upload that was cut off are not objects and would stay for ever.
		AbortIncompleteMultipartUpload: lifecycle.AbortIncompleteMultipartUpload{DaysAfterInitiation: 1},
	}}
	if err := s.client.SetBucketLifecycle(ctx, s.bucket, cfg); err != nil {
		return fmt.Errorf("retention rule on bucket %s: %w", s.bucket, err)
	}
	return nil
}

// Size reports whether key exists and how large it is.
func (s *MinIOStore) Size(ctx context.Context, key string) (int64, bool, error) {
	info, err := s.client.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return 0, false, nil
		}
		return 0, false, err
	}
	return info.Size, true, nil
}

// Upload stores the file. Large files go up in parts; every part carries an MD5
// that the server checks, and the object appears only when all parts are in.
func (s *MinIOStore) Upload(ctx context.Context, key, path string, size int64, meta map[string]string) error {
	info, err := s.client.FPutObject(ctx, s.bucket, key, path, minio.PutObjectOptions{
		ContentType:    "video/mp4",
		UserMetadata:   meta,
		SendContentMd5: true,
	})
	if err != nil {
		return err
	}
	if info.Size != size {
		// The file changed under us; the next scan sees the new size and replaces the object.
		return errors.New("stored " + strconv.FormatInt(info.Size, 10) + " bytes, expected " + strconv.FormatInt(size, 10))
	}
	return nil
}
