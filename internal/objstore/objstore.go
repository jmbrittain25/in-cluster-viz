// Package objstore reads and writes the S3 bucket that holds recorded data.
package objstore

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// Config comes from the environment. With no keys set, the usual AWS sources
// (instance or pod role) are used.
type Config struct {
	Endpoint, Bucket, Region string
	AccessKey, SecretKey     string
	TLS                      bool
}

func FromEnv() Config {
	get := func(k, d string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		return d
	}
	return Config{
		Endpoint: get("S3_ENDPOINT", "localhost:8333"), Bucket: get("S3_BUCKET", "viz"),
		Region: get("S3_REGION", "us-east-1"), TLS: get("S3_TLS", "false") == "true",
		AccessKey: os.Getenv("AWS_ACCESS_KEY_ID"), SecretKey: os.Getenv("AWS_SECRET_ACCESS_KEY"),
	}
}

// URL is the path-style address of a key, as ClickHouse expects it.
func (c Config) URL(key string) string {
	scheme := "http"
	if c.TLS {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s/%s/%s", scheme, c.Endpoint, c.Bucket, key)
}

type Store struct {
	Config
	c *minio.Client
}

func Open(cfg Config) (*Store, error) {
	creds := credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, "")
	if cfg.AccessKey == "" {
		creds = credentials.NewIAM("")
	}
	tr, err := minio.DefaultTransport(cfg.TLS)
	if err != nil {
		return nil, err
	}
	tr.MaxIdleConnsPerHost = 128 // a run is many small files, which are read side by side
	c, err := minio.New(cfg.Endpoint, &minio.Options{Creds: creds, Secure: cfg.TLS, Region: cfg.Region,
		BucketLookup: minio.BucketLookupPath, Transport: tr})
	if err != nil {
		return nil, err
	}
	return &Store{cfg, c}, nil
}

// EnsureBucket creates the bucket if it is missing.
func (s *Store) EnsureBucket(ctx context.Context) error {
	ok, err := s.c.BucketExists(ctx, s.Bucket)
	if err != nil || ok {
		return err
	}
	err = s.c.MakeBucket(ctx, s.Bucket, minio.MakeBucketOptions{Region: s.Region})
	switch minio.ToErrorResponse(err).Code {
	case "BucketAlreadyOwnedByYou", "BucketAlreadyExists": // another program was quicker
		return nil
	}
	return err
}

func (s *Store) Put(ctx context.Context, key string, data []byte) error {
	_, err := s.c.PutObject(ctx, s.Bucket, key, bytes.NewReader(data), int64(len(data)), minio.PutObjectOptions{})
	return err
}

func (s *Store) Remove(ctx context.Context, key string) error {
	return s.c.RemoveObject(ctx, s.Bucket, key, minio.RemoveObjectOptions{})
}

// RemoveAll removes every object under a prefix, which must end in a slash.
func (s *Store) RemoveAll(ctx context.Context, prefix string) error {
	if len(prefix) < 2 || !strings.HasSuffix(prefix, "/") {
		return fmt.Errorf("will not remove everything under %q", prefix)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	found := s.c.ListObjects(ctx, s.Bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true})
	for e := range s.c.RemoveObjects(ctx, s.Bucket, found, minio.RemoveObjectsOptions{}) {
		return e.Err
	}
	return nil
}

func (s *Store) Get(ctx context.Context, key string) ([]byte, error) {
	o, err := s.c.GetObject(ctx, s.Bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	defer o.Close()
	return io.ReadAll(o)
}

// GetRange reads up to n bytes of an object from an offset, or its last n bytes
// if the offset is negative. It also returns the size of the whole object. With
// n zero it reads everything. It makes one request, without the goroutine that
// Get costs.
func (s *Store) GetRange(ctx context.Context, key string, from, n int64) ([]byte, int64, error) {
	var opts minio.GetObjectOptions
	if n > 0 {
		end := from + n - 1
		if from < 0 {
			from, end = 0, -n
		}
		if err := opts.SetRange(from, end); err != nil {
			return nil, 0, err
		}
	}
	body, info, head, err := (minio.Core{Client: s.c}).GetObject(ctx, s.Bucket, key, opts)
	if err != nil {
		return nil, 0, err
	}
	defer body.Close()
	size := info.Size
	if r := head.Get("Content-Range"); r != "" { // bytes 0-99/1234
		fmt.Sscan(r[strings.LastIndexByte(r, '/')+1:], &size)
	}
	b := bytes.NewBuffer(make([]byte, 0, info.Size+512))
	_, err = b.ReadFrom(body)
	return b.Bytes(), size, err
}

// Modified tells when an object was last written.
func (s *Store) Modified(ctx context.Context, key string) (time.Time, error) {
	o, err := s.c.StatObject(ctx, s.Bucket, key, minio.StatObjectOptions{})
	return o.LastModified, err
}

func IsMissing(err error) bool {
	return err != nil && minio.ToErrorResponse(err).Code == "NoSuchKey"
}

type Object struct {
	Key  string
	Size int64
	ETag string // changes when the object is written again with other content
}

// List returns every object under a prefix.
func (s *Store) List(ctx context.Context, prefix string) ([]Object, error) {
	var out []Object
	for o := range s.c.ListObjects(ctx, s.Bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if o.Err != nil {
			return nil, o.Err
		}
		if !strings.HasSuffix(o.Key, "/") {
			out = append(out, Object{o.Key, o.Size, o.ETag})
		}
	}
	return out, nil
}

// Folders returns the names directly under a prefix.
func (s *Store) Folders(ctx context.Context, prefix string) ([]string, error) {
	var out []string
	for o := range s.c.ListObjects(ctx, s.Bucket, minio.ListObjectsOptions{Prefix: prefix}) {
		if o.Err != nil {
			return nil, o.Err
		}
		if strings.HasSuffix(o.Key, "/") {
			out = append(out, o.Key)
		}
	}
	return out, nil
}
