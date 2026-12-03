// Package storage wraps S3-compatible object storage.
package storage

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"mcp-relay/api/internal/config"
)

// Service provides uploads, deletes and presigned download URLs.
type Service struct {
	cfg    *config.Config
	log    *slog.Logger
	client *s3.Client
}

// New builds the storage service. It does not contact S3 until used.
func New(cfg *config.Config, log *slog.Logger) *Service {
	return &Service{cfg: cfg, log: log}
}

func (s *Service) s3client(ctx context.Context) (*s3.Client, error) {
	if s.client != nil {
		return s.client, nil
	}
	opts := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion(s.cfg.AWSRegion)}
	if s.cfg.AWSAccessKeyID != "" && s.cfg.AWSSecretAccessKey != "" {
		opts = append(opts, awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			s.cfg.AWSAccessKeyID, s.cfg.AWSSecretAccessKey, "",
		)))
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, err
	}
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		if s.cfg.AWSEndpointURLS3 != "" && !containsAmazonAWS(s.cfg.AWSEndpointURLS3) {
			o.BaseEndpoint = aws.String(s.cfg.AWSEndpointURLS3)
			o.UsePathStyle = true
		}
	})
	s.client = client
	return client, nil
}

func containsAmazonAWS(s string) bool {
	for i := 0; i+10 <= len(s); i++ {
		if s[i:i+10] == "amazonaws." {
			return true
		}
	}
	return false
}

// EnsureBucket creates the configured bucket when auto-creation is enabled.
func (s *Service) EnsureBucket(ctx context.Context) error {
	if !s.cfg.S3AutoCreateBucket {
		s.log.Info("skipping automatic bucket creation", "bucket", s.cfg.S3BucketName)
		return nil
	}
	client, err := s.s3client(ctx)
	if err != nil {
		return err
	}
	_, err = client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(s.cfg.S3BucketName)})
	if err == nil {
		return nil
	}
	var apiErr smithy.APIError
	if isNotFound(err, &apiErr) {
		_, createErr := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(s.cfg.S3BucketName)})
		if createErr != nil {
			return createErr
		}
		s.log.Info("created S3 bucket", "bucket", s.cfg.S3BucketName)
		return nil
	}
	return err
}

func isNotFound(err error, apiErr *smithy.APIError) bool {
	if ae, ok := err.(smithy.APIError); ok {
		*apiErr = ae
		switch ae.ErrorCode() {
		case "NotFound", "NoSuchBucket", "404":
			return true
		}
	}
	return false
}

// Upload stores an object and returns its key.
func (s *Service) Upload(ctx context.Context, key string, data []byte, contentType string, metadata map[string]string) (string, error) {
	client, err := s.s3client(ctx)
	if err != nil {
		return "", err
	}
	_, err = client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.cfg.S3BucketName),
		Key:         aws.String(key),
		Body:        bytes.NewReader(data),
		ContentType: aws.String(contentType),
		Metadata:    metadata,
	})
	if err != nil {
		return "", err
	}
	return key, nil
}

// Delete removes an object.
func (s *Service) Delete(ctx context.Context, key string) error {
	client, err := s.s3client(ctx)
	if err != nil {
		return err
	}
	_, err = client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.cfg.S3BucketName),
		Key:    aws.String(key),
	})
	return err
}

// PresignedURL returns a presigned GET URL.
func (s *Service) PresignedURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	client, err := s.s3client(ctx)
	if err != nil {
		return "", err
	}
	presigner := s3.NewPresignClient(client)
	out, err := presigner.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.cfg.S3BucketName),
		Key:    aws.String(key),
	}, func(o *s3.PresignOptions) {
		o.Expires = expiry
	})
	if err != nil {
		return "", err
	}
	return out.URL, nil
}

// LogoKey builds the deterministic object key used for server logos.
func LogoKey(serverID, filename string) string {
	ext := "jpg"
	if i := lastDot(filename); i >= 0 && i < len(filename)-1 {
		ext = filename[i+1:]
	}
	return fmt.Sprintf("logos/%s/%d.%s", serverID, time.Now().UnixMilli(), ext)
}

func lastDot(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '.' {
			return i
		}
	}
	return -1
}
