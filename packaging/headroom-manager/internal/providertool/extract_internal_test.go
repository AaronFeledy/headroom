package providertool

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestUnpackStopsWhenCancelled(t *testing.T) {
	var archive bytes.Buffer
	compressed := gzip.NewWriter(&archive)
	writer := tar.NewWriter(compressed)
	payload := []byte("synthetic agy\n")
	if err := writer.WriteHeader(&tar.Header{Name: tarEntryName, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(payload))}); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "download")
	if err := os.WriteFile(source, archive.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	destination := filepath.Join(dir, tarEntryName)
	if err := (Installer{}).unpack(ctx, source, destination); !errors.Is(err, context.Canceled) {
		t.Fatalf("unpack = %v, want context.Canceled", err)
	}
	if _, err := os.Lstat(destination); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("executable written after cancellation: %v", err)
	}
}
