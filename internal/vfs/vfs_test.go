package vfs

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/pkg/sftp"
)

type pipeRWC struct {
	io.ReadCloser
	io.WriteCloser
}

func (p pipeRWC) Close() error {
	_ = p.ReadCloser.Close()
	return p.WriteCloser.Close()
}

func newInProcessRemote(t *testing.T) *Remote {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	srv, err := sftp.NewServer(pipeRWC{ReadCloser: c2sR, WriteCloser: s2cW})
	if err != nil {
		t.Fatalf("sftp.NewServer: %v", err)
	}
	go func() { _ = srv.Serve() }()

	client, err := sftp.NewClientPipe(s2cR, c2sW, sftp.UseConcurrentWrites(true))
	if err != nil {
		_ = srv.Close()
		t.Fatalf("sftp.NewClientPipe: %v", err)
	}
	t.Cleanup(func() {
		_ = srv.Close()
		_ = s2cR.Close()
		_ = c2sW.Close()
		_ = client.Close()
	})
	return NewRemote(client)
}

func TestLocalOperationsAndHomeExpansion(t *testing.T) {
	ctx := context.Background()
	fs := NewLocal()
	root := t.TempDir()

	if fs.Kind() != "local" {
		t.Fatalf("Kind = %q", fs.Kind())
	}

	dir := filepath.Join(root, "sub")
	if err := fs.Mkdir(ctx, dir, 0o755); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if err := fs.Mkdir(ctx, dir, 0o755); err == nil {
		t.Fatal("Mkdir on existing directory should fail")
	}

	file := filepath.Join(dir, "hello.txt")
	w, err := fs.Create(ctx, file, 0o640)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := w.Write([]byte("world")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	entries, err := fs.List(ctx, dir)
	if err != nil || len(entries) != 1 || entries[0].Name != "hello.txt" {
		t.Fatalf("List = %#v, err=%v", entries, err)
	}

	dst := filepath.Join(dir, "renamed.txt")
	if err := fs.Rename(ctx, file, dst); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if _, err := fs.Lstat(ctx, dst); err != nil {
		t.Fatalf("Lstat renamed: %v", err)
	}
	if err := fs.Remove(ctx, dst); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	gotHome, err := fs.RealPath(ctx, "~")
	if err != nil || gotHome != home {
		t.Fatalf("RealPath(~) = %q, %v; want %q", gotHome, err, home)
	}
	gotSub, err := fs.RealPath(ctx, "~/docs")
	wantSub := filepath.Join(home, "docs")
	if err != nil || gotSub != wantSub {
		t.Fatalf("RealPath(~/docs) = %q, %v; want %q", gotSub, err, wantSub)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := fs.List(canceled, root); err == nil {
		t.Fatal("expected context error")
	}
}

func TestRemoteOperationsAndSafeRename(t *testing.T) {
	ctx := context.Background()
	r := newInProcessRemote(t)
	root := t.TempDir()

	if r.Kind() != "remote" {
		t.Fatalf("Kind = %q", r.Kind())
	}

	dir := r.Join(root, "newdir")
	if err := r.Mkdir(ctx, dir, 0o755); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if err := r.Mkdir(ctx, dir, 0o755); err == nil {
		t.Fatal("Mkdir on existing dir should fail")
	}

	existing := r.Join(root, "existing.txt")
	if err := os.WriteFile(existing, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Attempting to rename a non-existent source over an existing file must
	// fail AND must NOT delete the existing target file.
	if err := r.Rename(ctx, r.Join(root, "does-not-exist"), existing); err == nil {
		t.Fatal("rename from missing source should fail")
	}
	data, err := os.ReadFile(existing)
	if err != nil || string(data) != "precious" {
		t.Fatalf("existing file was damaged or removed: data=%q err=%v", data, err)
	}

	// Normal file create + overwrite rename should succeed.
	tmp := r.Join(root, ".tmp.part")
	w, err := r.Create(ctx, tmp, 0o600)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := w.Write([]byte("updated")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.Rename(ctx, tmp, existing); err != nil {
		t.Fatalf("Rename over existing: %v", err)
	}
	data, err = os.ReadFile(existing)
	if err != nil || string(data) != "updated" {
		t.Fatalf("updated file = %q, %v", data, err)
	}
}

func TestCreateDoesNotTruncateExistingFiles(t *testing.T) {
	for _, fs := range []FS{NewLocal(), newInProcessRemote(t)} {
		t.Run(fs.Kind(), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "existing.txt")
			if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			if w, err := fs.Create(t.Context(), path, 0o644); err == nil {
				_ = w.Close()
				t.Error("Create succeeded on an existing file")
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "original" {
				t.Fatalf("existing file damaged: got %q, err=%v", got, err)
			}
		})
	}
}

func TestIsSafeEntryName(t *testing.T) {
	for _, good := range []string{"a.txt", ".gitignore", "file name (1).tar.gz"} {
		if !isSafeEntryName(good) {
			t.Errorf("isSafeEntryName(%q) = false, want true", good)
		}
	}
	for _, bad := range []string{"", ".", "..", "../evil", "a/b", `a\b`, "a\x00b"} {
		if isSafeEntryName(bad) {
			t.Errorf("isSafeEntryName(%q) = true, want false", bad)
		}
	}
}
