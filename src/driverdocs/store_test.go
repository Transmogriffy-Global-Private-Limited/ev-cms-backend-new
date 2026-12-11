package driverdocs

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/uuid"
)

var (
	dummyPDF = append([]byte("%PDF-1.4\n"), bytes.Repeat([]byte("x"), 32)...)
	dummyPNG = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 32)...)
)

func TestDocumentStoreRoundTripAndTamper(t *testing.T) {
	root := filepath.Join(t.TempDir(), "docs")
	if _, err := NewDocumentStore(root, "v1", []byte("short")); err == nil {
		t.Fatal("short key accepted")
	}
	store, err := NewDocumentStore(root, "v1", bytes.Repeat([]byte("k"), 32))
	if err != nil {
		t.Fatal(err)
	}
	cpo, fileA, fileB := uuid.New(), uuid.New(), uuid.New()
	keyA, err := store.Put(cpo, fileA, dummyPDF)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(keyA, fileA); err != nil || !bytes.Equal(got, dummyPDF) {
		t.Fatalf("get = %v", err)
	}
	if _, err := store.Get(keyA, fileB); err == nil {
		t.Fatal("opened with the wrong file ID")
	}
	if _, err := store.Put(cpo, fileA, dummyPDF); err == nil {
		t.Fatal("overwrote an existing file")
	}
	// Windows has no POSIX permission bits (Go reports 0777/0666 there).
	if info, _ := os.Stat(filepath.Join(root, cpo.String())); runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode %v", info.Mode())
	}
	for _, key := range []string{"../etc/passwd", cpo.String() + "/x.enc", "/abs/" + fileA.String() + ".enc"} {
		if _, err := store.Get(key, fileA); err == nil {
			t.Fatalf("key %q accepted", key)
		}
	}
	if err := store.Delete(keyA); err != nil || store.Delete(keyA) != nil {
		t.Fatalf("delete = %v", err)
	}
	other, _ := NewDocumentStore(root, "v1", bytes.Repeat([]byte("z"), 32))
	keyB, _ := store.Put(cpo, fileB, dummyPNG)
	if _, err := other.Get(keyB, fileB); err == nil {
		t.Fatal("opened with the wrong key")
	}
}
