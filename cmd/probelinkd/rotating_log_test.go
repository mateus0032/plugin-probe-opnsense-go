package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotatingFileWriter_RotatesOnMaxBytes(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "monitor_link.log")

	w, err := newRotatingFileWriter(logPath, 50)
	if err != nil {
		t.Fatalf("newRotatingFileWriter failed: %v", err)
	}
	defer w.Close()

	line := strings.Repeat("a", 29) + "\n" // 30 bytes
	if _, err := w.Write([]byte(line)); err != nil {
		t.Fatalf("first write failed: %v", err)
	}

	// Segunda escrita ultrapassa 50 bytes (30 + 30 > 50) e deve rotacionar.
	line2 := strings.Repeat("b", 29) + "\n" // 30 bytes
	if _, err := w.Write([]byte(line2)); err != nil {
		t.Fatalf("second write failed: %v", err)
	}

	curBytes, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read current log failed: %v", err)
	}
	if string(curBytes) != line2 {
		t.Fatalf("expected current log to contain line2, got %q", string(curBytes))
	}

	oldBytes, err := os.ReadFile(logPath + ".old")
	if err != nil {
		t.Fatalf("read backup log failed: %v", err)
	}
	if string(oldBytes) != line {
		t.Fatalf("expected backup log to contain line1, got %q", string(oldBytes))
	}
}

func TestRotatingFileWriter_RotatesOversizedFileOnStartup(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "monitor_link.log")

	initial := strings.Repeat("x", 100)
	if err := os.WriteFile(logPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("seed log failed: %v", err)
	}

	w, err := newRotatingFileWriter(logPath, 50)
	if err != nil {
		t.Fatalf("newRotatingFileWriter failed: %v", err)
	}
	defer w.Close()

	if _, err := w.Write([]byte("fresh\n")); err != nil {
		t.Fatalf("write after startup rotation failed: %v", err)
	}

	curBytes, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read current log failed: %v", err)
	}
	if string(curBytes) != "fresh\n" {
		t.Fatalf("expected fresh log content, got %q", string(curBytes))
	}

	oldBytes, err := os.ReadFile(logPath + ".old")
	if err != nil {
		t.Fatalf("read backup log failed: %v", err)
	}
	if string(oldBytes) != initial {
		t.Fatalf("expected backup to contain initial oversized content")
	}
}
