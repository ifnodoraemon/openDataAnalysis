package local

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ifnodoraemon/openDataAnalysis/storage"
)

type failingReader struct {
	err error
}

func (r failingReader) Read([]byte) (int, error) {
	return 0, r.err
}

func TestLocalStorageAtomicPutAndCleanupOnFailure(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	store := New(root, "")

	key := "workspaces/ws_1/files/f_1/source/data.csv"
	obj, err := store.Put(ctx, storage.PutObjectRequest{
		Key:         key,
		Body:        strings.NewReader("a,b\n1,2\n"),
		Size:        8,
		ContentType: "text/csv",
	})
	if err != nil {
		t.Fatalf("initial put failed: %v", err)
	}
	if obj.Size != 8 || obj.ETag == "" {
		t.Fatalf("unexpected stored object: %#v", obj)
	}

	// Failing Put on the same key must not corrupt the existing file and must leave no temp files behind.
	_, err = store.Put(ctx, storage.PutObjectRequest{
		Key:  key,
		Body: failingReader{err: errors.New("read failed")},
	})
	if err == nil {
		t.Fatal("expected Put with failing reader to fail")
	}

	rc, err := store.Get(ctx, key)
	if err != nil {
		t.Fatalf("get original after failed overwrite: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "a,b\n1,2\n" {
		t.Fatalf("expected original content preserved, got %q", string(got))
	}

	entries, err := os.ReadDir(filepath.Join(root, "workspaces/ws_1/files/f_1/source"))
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "data.csv" {
		t.Fatalf("expected no stray temp files, got %#v", entries)
	}
}

func TestLocalStorageDeleteCleansEmptyParentDirs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	store := New(root, "")

	key1 := "workspaces/ws_1/files/f_1/source/a.csv"
	key2 := "workspaces/ws_1/files/f_2/source/b.csv"
	if _, err := store.Put(ctx, storage.PutObjectRequest{Key: key1, Body: bytes.NewBufferString("a")}); err != nil {
		t.Fatalf("put key1: %v", err)
	}
	if _, err := store.Put(ctx, storage.PutObjectRequest{Key: key2, Body: bytes.NewBufferString("b")}); err != nil {
		t.Fatalf("put key2: %v", err)
	}

	if err := store.Delete(ctx, key1); err != nil {
		t.Fatalf("delete key1: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "workspaces/ws_1/files/f_1")); !os.IsNotExist(err) {
		t.Fatalf("expected empty parent directory f_1 to be removed, stat err=%v", err)
	}
	// Shared ancestors with sibling files must remain.
	if _, err := os.Stat(filepath.Join(root, "workspaces/ws_1/files/f_2/source/b.csv")); err != nil {
		t.Fatalf("expected sibling file b.csv to remain: %v", err)
	}

	if err := store.Delete(ctx, key2); err != nil {
		t.Fatalf("delete key2: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "workspaces")); !os.IsNotExist(err) {
		t.Fatalf("expected empty workspaces dir to be removed, stat err=%v", err)
	}
	// Root directory itself must stay intact.
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		t.Fatalf("expected root dir to remain intact, info=%v err=%v", info, err)
	}
}

func TestLocalStorageRejectsPrefixBypass(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	root := filepath.Join(base, "store")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	store := New(root, "")

	for _, bad := range []string{"", "../store2/evil.txt", "/etc/passwd"} {
		if _, err := store.resolvePath(bad); err == nil {
			t.Fatalf("expected invalid key %q to be rejected", bad)
		}
	}
}
