// Package storage stores uploaded media files and builds their public URLs.
//
// Two drivers: "r2" writes to S3-compatible object storage (Cloudflare R2)
// served from a custom domain; "local" writes to a directory that the API
// serves under /media/ — for development and the e2e stack only.
package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const (
	DriverLocal = "local"
	DriverR2    = "r2"
)

// Store puts objects and turns keys into public URLs.
type Store interface {
	Put(ctx context.Context, key, contentType string, data []byte) error
	URL(key string) string
}

// ObjectStore is a Store that can also hold private, short-lived objects: the
// photos Tanya Alam receives. They are read back by the server, never served
// publicly, and deleted within 24 hours.
type ObjectStore interface {
	Store
	// PresignPut returns a URL the client can PUT the object to, valid for
	// ttl. A driver that cannot presign returns ErrPresignUnsupported; the
	// caller then receives the upload through the API instead.
	PresignPut(ctx context.Context, key, contentType string, ttl time.Duration) (string, error)
	// Get reads an object, refusing one larger than maxObjectBytes.
	Get(ctx context.Context, key string) ([]byte, error)
	// Delete removes an object; a missing object is not an error.
	Delete(ctx context.Context, key string) error
	// Copy duplicates src to dst.
	Copy(ctx context.Context, src, dst string) error
}

// ErrPresignUnsupported is returned by drivers without presigned uploads.
var ErrPresignUnsupported = errors.New("storage: presigned upload not supported by this driver")

// ErrInvalidKey is returned for a key that could escape the storage root.
var ErrInvalidKey = errors.New("storage: invalid object key")

// ErrObjectTooLarge is returned by Get for an object over maxObjectBytes.
var ErrObjectTooLarge = errors.New("storage: object too large")

// maxObjectBytes bounds Get: a photo is at most a few hundred KB after the app
// resizes it, so anything near this is not a photo.
const maxObjectBytes = 12 << 20

// validKey accepts keys like "nature/tmp/<uuid>.jpg" and rejects anything that
// is absolute or climbs out with "..".
func validKey(key string) error {
	if key == "" || strings.HasPrefix(key, "/") || strings.Contains(key, "\\") || strings.ContainsRune(key, 0) {
		return ErrInvalidKey
	}
	for _, part := range strings.Split(key, "/") {
		if part == ".." || part == "." || part == "" {
			return ErrInvalidKey
		}
	}
	return nil
}

// Config is the MEDIA_* environment.
type Config struct {
	Driver        string
	PublicBaseURL string
	LocalDir      string
	S3Endpoint    string
	S3Bucket      string
	S3AccessKey   string
	S3SecretKey   string
	Production    bool
}

// defaultLocalDir is where development uploads live without MEDIA_LOCAL_DIR:
// ~/.arunika/media. Not the OS temp dir, which macOS empties on its own and
// leaves the database pointing at files that 404.
func defaultLocalDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".arunika", "media")
	}
	return filepath.Join(os.TempDir(), "arunika-media")
}

// ConfigFromEnv reads MEDIA_* (and APP_ENV) with development defaults.
func ConfigFromEnv() Config {
	c := Config{
		Driver:        os.Getenv("MEDIA_DRIVER"),
		PublicBaseURL: os.Getenv("MEDIA_PUBLIC_BASE_URL"),
		LocalDir:      os.Getenv("MEDIA_LOCAL_DIR"),
		S3Endpoint:    os.Getenv("MEDIA_S3_ENDPOINT"),
		S3Bucket:      os.Getenv("MEDIA_S3_BUCKET"),
		S3AccessKey:   os.Getenv("MEDIA_S3_ACCESS_KEY_ID"),
		S3SecretKey:   os.Getenv("MEDIA_S3_SECRET_ACCESS_KEY"),
		Production:    os.Getenv("APP_ENV") == "production",
	}
	if c.Driver == "" {
		c.Driver = DriverLocal
	}
	if c.Driver == DriverLocal {
		if c.LocalDir == "" {
			c.LocalDir = defaultLocalDir()
		}
		// A relative URL: each client resolves it against the API host it
		// called, so a phone on ngrok and the backoffice on localhost both
		// reach the files.
		if c.PublicBaseURL == "" {
			c.PublicBaseURL = "/media/"
		}
	}
	if c.PublicBaseURL != "" && !strings.HasSuffix(c.PublicBaseURL, "/") {
		c.PublicBaseURL += "/"
	}
	return c
}

// Validate rejects configurations that would ship broken media: production
// must use R2 behind a custom domain, because r2.dev is blocked by Internet
// Positif in Indonesia.
func (c Config) Validate() error {
	switch c.Driver {
	case DriverLocal:
		if c.Production {
			return errors.New("MEDIA_DRIVER must be r2 in production")
		}
	case DriverR2:
		for name, v := range map[string]string{
			"MEDIA_S3_ENDPOINT": c.S3Endpoint, "MEDIA_S3_BUCKET": c.S3Bucket,
			"MEDIA_S3_ACCESS_KEY_ID": c.S3AccessKey, "MEDIA_S3_SECRET_ACCESS_KEY": c.S3SecretKey,
			"MEDIA_PUBLIC_BASE_URL": c.PublicBaseURL,
		} {
			if v == "" {
				return fmt.Errorf("%s is required when MEDIA_DRIVER=r2", name)
			}
		}
	default:
		return fmt.Errorf("unknown MEDIA_DRIVER %q", c.Driver)
	}
	if c.Driver == DriverLocal && c.PublicBaseURL == "/media/" {
		return nil
	}
	u, err := url.Parse(c.PublicBaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("MEDIA_PUBLIC_BASE_URL %q must be an absolute http(s) URL", c.PublicBaseURL)
	}
	if c.Production && (u.Scheme != "https" || strings.HasSuffix(u.Hostname(), "r2.dev")) {
		return fmt.Errorf("MEDIA_PUBLIC_BASE_URL %q must be an https custom domain in production (r2.dev is blocked in Indonesia)", c.PublicBaseURL)
	}
	return nil
}

// New builds the configured store.
func New(c Config) (ObjectStore, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if c.Driver == DriverLocal {
		return &Local{Dir: c.LocalDir, BaseURL: c.PublicBaseURL}, nil
	}
	client := s3.New(s3.Options{
		BaseEndpoint: aws.String(c.S3Endpoint),
		Region:       "auto",
		Credentials:  credentials.NewStaticCredentialsProvider(c.S3AccessKey, c.S3SecretKey, ""),
		UsePathStyle: true,
	})
	return &R2{client: client, bucket: c.S3Bucket, baseURL: c.PublicBaseURL}, nil
}

// MustNew is New for startup wiring, where a bad configuration is fatal
// (main.go validates the environment before this runs).
func MustNew(c Config) ObjectStore {
	s, err := New(c)
	if err != nil {
		panic("media storage: " + err.Error())
	}
	return s
}

// Local writes objects to a directory.
type Local struct {
	Dir     string
	BaseURL string
}

func (l *Local) Put(_ context.Context, key, _ string, data []byte) error {
	path, err := l.path(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func (l *Local) URL(key string) string { return l.BaseURL + key }

func (l *Local) path(key string) (string, error) {
	if err := validKey(key); err != nil {
		return "", err
	}
	return filepath.Join(l.Dir, filepath.FromSlash(key)), nil
}

func (l *Local) PresignPut(context.Context, string, string, time.Duration) (string, error) {
	return "", ErrPresignUnsupported
}

func (l *Local) Get(_ context.Context, key string) ([]byte, error) {
	path, err := l.path(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return readCapped(f)
}

func (l *Local) Delete(_ context.Context, key string) error {
	path, err := l.path(key)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (l *Local) Copy(ctx context.Context, src, dst string) error {
	data, err := l.Get(ctx, src)
	if err != nil {
		return err
	}
	return l.Put(ctx, dst, "", data)
}

// readCapped reads at most maxObjectBytes and fails on anything longer.
func readCapped(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxObjectBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxObjectBytes {
		return nil, ErrObjectTooLarge
	}
	return data, nil
}

// R2 writes objects to an S3-compatible bucket.
type R2 struct {
	client  *s3.Client
	bucket  string
	baseURL string
}

func (r *R2) PresignPut(ctx context.Context, key, contentType string, ttl time.Duration) (string, error) {
	if err := validKey(key); err != nil {
		return "", err
	}
	req, err := s3.NewPresignClient(r.client).PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(r.bucket),
		Key:         aws.String(key),
		ContentType: aws.String(contentType),
	}, s3.WithPresignExpires(ttl))
	if err != nil {
		return "", err
	}
	return req.URL, nil
}

func (r *R2) Get(ctx context.Context, key string) ([]byte, error) {
	if err := validKey(key); err != nil {
		return nil, err
	}
	out, err := r.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(r.bucket), Key: aws.String(key)})
	if err != nil {
		return nil, err
	}
	defer func() { _ = out.Body.Close() }()
	return readCapped(out.Body)
}

func (r *R2) Delete(ctx context.Context, key string) error {
	if err := validKey(key); err != nil {
		return err
	}
	_, err := r.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(r.bucket), Key: aws.String(key)})
	return err
}

func (r *R2) Copy(ctx context.Context, src, dst string) error {
	if err := validKey(src); err != nil {
		return err
	}
	if err := validKey(dst); err != nil {
		return err
	}
	_, err := r.client.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket:     aws.String(r.bucket),
		Key:        aws.String(dst),
		CopySource: aws.String(r.bucket + "/" + src),
	})
	return err
}

func (r *R2) Put(ctx context.Context, key, contentType string, data []byte) error {
	_, err := r.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(r.bucket),
		Key:         aws.String(key),
		Body:        bytes.NewReader(data),
		ContentType: aws.String(contentType),
		// Keys are content hashes, so an object never changes.
		CacheControl: aws.String("public, max-age=31536000, immutable"),
	})
	return err
}

func (r *R2) URL(key string) string { return r.baseURL + key }
