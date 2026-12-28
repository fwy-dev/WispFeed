package objectstore

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
)

func TestPrivateBucket(t *testing.T) {
	endpoint := os.Getenv("TEST_MINIO_ENDPOINT")
	if endpoint == "" {
		t.Skip("make test-minio runs this test against local MinIO")
	}
	bucket := "test-" + strings.ToLower(rand.Text())
	store, err := New(endpoint, bucket, os.Getenv("MINIO_ROOT_USER"), os.Getenv("MINIO_ROOT_PASSWORD"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const key = "images/1/sample.png"
	data := []byte("object store round trip")
	if err := store.Put(ctx, key, bytes.NewReader(data), int64(len(data)), "image/png"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Remove(ctx, key); err != nil {
			t.Error(err)
		}
		if err := store.client.RemoveBucket(ctx, bucket); err != nil {
			t.Error(err)
		}
	}()
	obj, err := store.client.GetObject(ctx, bucket, key, minio.GetObjectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer obj.Close()
	info, err := obj.Stat()
	if err != nil || info.ContentType != "image/png" {
		t.Fatalf("content type %q: %v", info.ContentType, err)
	}
	got, err := io.ReadAll(obj)
	if err != nil || !bytes.Equal(data, got) {
		t.Fatalf("round trip: %v, %v", got, err)
	}
	policy, err := store.client.GetBucketPolicy(ctx, bucket)
	if err != nil || policy != "" {
		t.Fatalf("unexpected bucket policy %q: %v", policy, err)
	}
}
