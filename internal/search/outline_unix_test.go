//go:build unix

package search

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestCodeOutlineRejectsFIFO(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe.go")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo unsupported: %v", err)
	}
	if _, err := CodeOutline(fifo, OutlineOptions{}, nil); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("expected non-regular file error for FIFO, got %v", err)
	}
}
