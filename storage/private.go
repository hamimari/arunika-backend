package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// PrivateStore keeps family files (voice clues). Nothing in it has a URL: the
// API reads the bytes and serves them itself.
type PrivateStore interface {
	Put(ctx context.Context, key, contentType string, data []byte) error
	Get(ctx context.Context, key string) ([]byte, error)
	// Delete succeeds when the object is already gone.
	Delete(ctx context.Context, key string) error
}

var (
	ErrObjectNotFound = errors.New("object not found")
	ErrBadKey         = errors.New("bad object key")
)

// maxPrivateObject bounds a read; voice clues are far smaller.
const maxPrivateObject = 1 << 20

func checkKey(key string) error {
	if key == "" || strings.Contains(key, "..") || strings.HasPrefix(key, "/") ||
		strings.Contains(key, `\`) || strings.ContainsRune(key, 0) {
		return ErrBadKey
	}
	return nil
}

// PrivateConfig is the MEDIA_PRIVATE_* environment.
type PrivateConfig struct {
	Driver       string
	LocalDir     string
	S3Endpoint   string
	S3Bucket     string
	S3AccessKey  string
	S3SecretKey  string
	Production   bool
	PublicBucket string // MEDIA_S3_BUCKET, which the private one must not be
	PublicDir    string // the public local directory, likewise
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// PrivateConfigFromEnv reads MEDIA_PRIVATE_*; endpoint and keys default to the
// public MEDIA_S3_* ones.
func PrivateConfigFromEnv() PrivateConfig {
	public := ConfigFromEnv()
	c := PrivateConfig{
		Driver:       envOr("MEDIA_PRIVATE_DRIVER", DriverLocal),
		LocalDir:     os.Getenv("MEDIA_PRIVATE_LOCAL_DIR"),
		S3Endpoint:   envOr("MEDIA_PRIVATE_S3_ENDPOINT", public.S3Endpoint),
		S3Bucket:     os.Getenv("MEDIA_PRIVATE_S3_BUCKET"),
		S3AccessKey:  envOr("MEDIA_PRIVATE_S3_ACCESS_KEY_ID", public.S3AccessKey),
		S3SecretKey:  envOr("MEDIA_PRIVATE_S3_SECRET_ACCESS_KEY", public.S3SecretKey),
		Production:   public.Production,
		PublicBucket: public.S3Bucket,
	}
	if public.Driver == DriverLocal {
		c.PublicDir = public.LocalDir
	}
	if c.Driver == DriverLocal && c.LocalDir == "" {
		c.LocalDir = filepath.Join(filepath.Dir(defaultLocalDir()), "private")
	}
	return c
}

// within reports whether dir is parent or sits under it.
func within(dir, parent string) bool {
	rel, err := filepath.Rel(filepath.Clean(parent), filepath.Clean(dir))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Validate refuses a configuration that could publish family files:
// production needs R2 and a bucket of its own.
func (c PrivateConfig) Validate() error {
	switch c.Driver {
	case DriverLocal:
		if c.Production {
			return errors.New("MEDIA_PRIVATE_DRIVER must be r2 in production")
		}
		if c.LocalDir == "" {
			return errors.New("MEDIA_PRIVATE_LOCAL_DIR is required")
		}
		if c.PublicDir != "" && within(c.LocalDir, c.PublicDir) {
			return errors.New("MEDIA_PRIVATE_LOCAL_DIR must be outside the public media directory")
		}
	case DriverR2:
		for name, v := range map[string]string{
			"MEDIA_PRIVATE_S3_ENDPOINT": c.S3Endpoint, "MEDIA_PRIVATE_S3_BUCKET": c.S3Bucket,
			"MEDIA_PRIVATE_S3_ACCESS_KEY_ID": c.S3AccessKey, "MEDIA_PRIVATE_S3_SECRET_ACCESS_KEY": c.S3SecretKey,
		} {
			if v == "" {
				return fmt.Errorf("%s is required when MEDIA_PRIVATE_DRIVER=r2", name)
			}
		}
		if c.S3Bucket == c.PublicBucket {
			return errors.New("MEDIA_PRIVATE_S3_BUCKET must differ from the public MEDIA_S3_BUCKET")
		}
	default:
		return fmt.Errorf("unknown MEDIA_PRIVATE_DRIVER %q", c.Driver)
	}
	return nil
}

// NewPrivate builds the configured private store.
func NewPrivate(c PrivateConfig) (PrivateStore, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if c.Driver == DriverLocal {
		return &LocalPrivate{Dir: c.LocalDir}, nil
	}
	client := s3.New(s3.Options{
		BaseEndpoint: aws.String(c.S3Endpoint),
		Region:       "auto",
		Credentials:  credentials.NewStaticCredentialsProvider(c.S3AccessKey, c.S3SecretKey, ""),
		UsePathStyle: true,
	})
	return &R2Private{client: client, bucket: c.S3Bucket}, nil
}

// MustNewPrivate is NewPrivate for startup wiring (main.go validates first).
func MustNewPrivate(c PrivateConfig) PrivateStore {
	s, err := NewPrivate(c)
	if err != nil {
		panic("private storage: " + err.Error())
	}
	return s
}

// LocalPrivate keeps files in a directory the API never serves.
type LocalPrivate struct{ Dir string }

func (l *LocalPrivate) path(key string) (string, error) {
	if err := checkKey(key); err != nil {
		return "", err
	}
	return filepath.Join(l.Dir, filepath.FromSlash(key)), nil
}

func (l *LocalPrivate) Put(_ context.Context, key, _ string, data []byte) error {
	path, err := l.path(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func (l *LocalPrivate) Get(_ context.Context, key string) ([]byte, error) {
	path, err := l.path(key)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path) // #nosec G304 -- key checked above
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrObjectNotFound
	}
	return data, err
}

func (l *LocalPrivate) Delete(_ context.Context, key string) error {
	path, err := l.path(key)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// R2Private is a bucket with no public access.
type R2Private struct {
	client *s3.Client
	bucket string
}

func (r *R2Private) Put(ctx context.Context, key, contentType string, data []byte) error {
	if err := checkKey(key); err != nil {
		return err
	}
	_, err := r.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:       aws.String(r.bucket),
		Key:          aws.String(key),
		Body:         bytes.NewReader(data),
		ContentType:  aws.String(contentType),
		CacheControl: aws.String("private, no-store"),
	})
	return err
}

func (r *R2Private) Get(ctx context.Context, key string) ([]byte, error) {
	if err := checkKey(key); err != nil {
		return nil, err
	}
	out, err := r.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(r.bucket), Key: aws.String(key)})
	var missing *types.NoSuchKey
	if errors.As(err, &missing) {
		return nil, ErrObjectNotFound
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = out.Body.Close() }()
	return io.ReadAll(io.LimitReader(out.Body, maxPrivateObject))
}

func (r *R2Private) Delete(ctx context.Context, key string) error {
	if err := checkKey(key); err != nil {
		return err
	}
	_, err := r.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(r.bucket), Key: aws.String(key)})
	return err
}
