package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWritePrivateFileReportsRenameFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "destination")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}

	if err := writePrivateFile(path, []byte("private data")); err == nil {
		t.Fatal("replacing a directory with a file returned no error")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) || !entries[0].IsDir() {
		t.Fatalf("failed write changed the destination or left a temporary file: %v", entries)
	}
}

func TestWritePrivateFileReportsDirectoryPermissionError(t *testing.T) {
	dir := t.TempDir()
	// Creating and renaming a file need write and search permission. Opening
	// the directory to sync it also needs read permission.
	if err := os.Chmod(dir, 0300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0700); err != nil {
			t.Error(err)
		}
	})
	opened, err := os.Open(dir)
	if err == nil {
		opened.Close()
		t.Skip("this process can open a directory without read permission")
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("opening the test directory: %v", err)
	}

	path := filepath.Join(dir, "destination")
	const contents = "private data"
	if err := writePrivateFile(path, []byte(contents)); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("writePrivateFile returned %v, want the directory permission error", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the published file: %v", err)
	}
	if string(data) != contents {
		t.Fatalf("published file contains %q, want %q", data, contents)
	}
}
