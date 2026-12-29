package s3storage

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/brionac626/commerce-backend/internal/platform"
	"github.com/brionac626/commerce-backend/internal/ports"
)

const presignExpiry = 5 * time.Minute

var nonSafeChars = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// MinioAdapter implements ports.StorageProvider using dual clients so Docker-internal
// operations hit S3_ENDPOINT while presigned PUT URLs are signed for S3_PUBLIC_URL.
type MinioAdapter struct {
	internalClient *minio.Client
	presignClient  *minio.Client
	bucket         string
	region         string
	publicBaseURL  string
}

// Config configures MinioAdapter.
type Config struct {
	Endpoint  string
	PublicURL string
	Bucket    string
	AccessKey string
	SecretKey string
	UseSSL    bool
	Region    string
}

// NewMinioAdapter initializes internal and offline-signing public MinIO clients.
func NewMinioAdapter(cfg Config) (*MinioAdapter, error) {
	internalParsed, err := parseEndpoint(cfg.Endpoint, cfg.UseSSL)
	if err != nil {
		return nil, fmt.Errorf("parse S3 endpoint: %w", err)
	}
	publicURL := cfg.PublicURL
	if publicURL == "" {
		publicURL = cfg.Endpoint
	}
	publicParsed, err := parseEndpoint(publicURL, cfg.UseSSL)
	if err != nil {
		return nil, fmt.Errorf("parse S3 public URL: %w", err)
	}

	region := cfg.Region
	if region == "" {
		region = "us-east-1"
	}

	internalClient, err := minio.New(internalParsed.host, &minio.Options{
		Creds:        credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure:       internalParsed.secure,
		Region:       region,
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		return nil, fmt.Errorf("create internal minio client: %w", err)
	}

	// Provide static Region + BucketLookupPath so PresignedPutObject computes SigV4 locally
	// for the browser-facing host without attempting a region lookup over the network.
	presignClient, err := minio.New(publicParsed.host, &minio.Options{
		Creds:        credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure:       publicParsed.secure,
		Region:       region,
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		return nil, fmt.Errorf("create presign minio client: %w", err)
	}

	return &MinioAdapter{
		internalClient: internalClient,
		presignClient:  presignClient,
		bucket:         cfg.Bucket,
		region:         region,
		publicBaseURL:  strings.TrimRight(publicParsed.fullURL, "/"),
	}, nil
}

// EnsureBucket idempotently creates the target bucket and applies a public read-only policy.
func (m *MinioAdapter) EnsureBucket(ctx context.Context) error {
	var lastErr error
	for attempt := 1; attempt <= 10; attempt++ {
		exists, err := m.internalClient.BucketExists(ctx, m.bucket)
		if err == nil {
			if !exists {
				if err := m.internalClient.MakeBucket(ctx, m.bucket, minio.MakeBucketOptions{Region: m.region}); err != nil {
					return fmt.Errorf("make bucket %s: %w", m.bucket, err)
				}
			}
			policy := fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":["*"]},"Action":["s3:GetObject"],"Resource":["arn:aws:s3:::%s/*"]}]}`, m.bucket)
			if err := m.internalClient.SetBucketPolicy(ctx, m.bucket, policy); err != nil {
				return fmt.Errorf("set bucket policy on %s: %w", m.bucket, err)
			}
			return nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return fmt.Errorf("ensure bucket %s after retries: %w", m.bucket, lastErr)
}

type parsedEndpoint struct {
	host    string
	secure  bool
	fullURL string
}

func parseEndpoint(raw string, defaultSSL bool) (parsedEndpoint, error) {
	if !strings.Contains(raw, "://") {
		scheme := "http"
		if defaultSSL {
			scheme = "https"
		}
		raw = scheme + "://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return parsedEndpoint{}, fmt.Errorf("invalid endpoint %q", raw)
	}
	return parsedEndpoint{
		host:    u.Host,
		secure:  u.Scheme == "https",
		fullURL: u.Scheme + "://" + u.Host,
	}, nil
}

// PresignPut generates a short-lived presigned PUT URL and public read URL for an image upload.
func (m *MinioAdapter) PresignPut(ctx context.Context, input ports.PresignUploadInput) (ports.PresignUploadOutput, error) {
	cleanName := sanitizeFilename(input.Filename)
	objectKey := fmt.Sprintf("products/%s/%s-%s", time.Now().UTC().Format("2006/01"), platform.NewUUIDv7().String(), cleanName)

	presignedURL, err := m.presignClient.PresignedPutObject(ctx, m.bucket, objectKey, presignExpiry)
	if err != nil {
		return ports.PresignUploadOutput{}, fmt.Errorf("presign put object: %w", err)
	}

	return ports.PresignUploadOutput{
		UploadURL:        presignedURL.String(),
		ObjectKey:        objectKey,
		PublicURL:        fmt.Sprintf("%s/%s/%s", m.publicBaseURL, m.bucket, objectKey),
		ExpiresInSeconds: int(presignExpiry.Seconds()),
	}, nil
}

func sanitizeFilename(name string) string {
	base := path.Base(strings.ReplaceAll(name, "\\", "/"))
	sanitized := nonSafeChars.ReplaceAllString(base, "-")
	sanitized = strings.Trim(sanitized, "-.")
	if sanitized == "" {
		return "image.bin"
	}
	return sanitized
}
