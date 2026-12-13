package transfer

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pkg/sftp"

	"sshtui/internal/sftpsession"
	"sshtui/internal/vfs"
)

func TestNonAtomicOverwriteAcrossAliases(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "a.txt")
	mustWrite(t, file, "payload")
	a, b := newFileServer(t), newFileServer(t)
	p, err := BuildPlan(context.Background(), LeftToRight, "alias A -> alias B", a, b, []string{file}, root)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManagerWithOptions(1, false)
	defer m.Close()
	result := waitJob(t, m, m.Start(p, PolicyOverwrite))
	if result.State != JobDone || result.DoneBytes != result.TotalBytes {
		t.Errorf("unexpected job: %#v", result)
	}
	assertFile(t, file, "payload")
	assertNoTemp(t, root)
}

func TestShortDownloadKeepsOriginal(t *testing.T) {
	srcRoot, dstRoot, _, dst := setup(t)
	src := newFileServer(t)
	file := filepath.Join(srcRoot, "a.txt")
	target := filepath.Join(dstRoot, "a.txt")
	mustWrite(t, target, "original")
	p, err := BuildPlan(context.Background(), Download, "a", src, dst, []string{file}, dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(file, 2); err != nil {
		t.Fatal(err)
	}
	m := NewManager(1)
	defer m.Close()
	result := waitJob(t, m, m.Start(p, PolicyOverwrite))
	if result.State != JobFailed || result.Failed != 1 || result.Percent >= 100 {
		t.Errorf("unexpected job: %#v", result)
	}
	assertFile(t, target, "original")
	assertNoTemp(t, dstRoot)
}

func TestRejectedDirectoryBlocksSubtree(t *testing.T) {
	srcRoot, dstRoot, _, dst := setup(t)
	src := newFileServer(t)
	original := t.TempDir()
	if err := os.Symlink(original, filepath.Join(dstRoot, "dir")); err != nil {
		t.Fatal(err)
	}
	p, err := BuildPlan(context.Background(), Download, "a", src, dst, []string{filepath.Join(srcRoot, "dir")}, dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(1)
	defer m.Close()
	result := waitJob(t, m, m.Start(p, PolicyOverwrite))
	if result.State != JobFailed || result.Skipped != 1 {
		t.Fatalf("expected directory failure and skipped child, got %#v", result)
	}
	if _, err := os.Stat(filepath.Join(original, "b.txt")); !os.IsNotExist(err) {
		t.Errorf("state=%s, error=%s, still wrote child outside destination", result.State, result.Error)
	}
}

type denyOperation struct {
	sftp.FileCmder
	method string
}

func (h denyOperation) Filecmd(r *sftp.Request) error {
	if r.Method == h.method {
		return os.ErrPermission
	}
	return h.FileCmder.Filecmd(r)
}

func newMemoryClient(t *testing.T, handlers sftp.Handlers) *sftp.Client {
	t.Helper()
	r1, w1 := io.Pipe()
	r2, w2 := io.Pipe()
	srv := sftp.NewRequestServer(pipeRWC{r1, w2}, handlers)
	go srv.Serve()
	cl, err := sftp.NewClientPipe(r2, w1, sftp.UseConcurrentWrites(true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = srv.Close()
		_ = r2.Close()
		_ = w1.Close()
		_ = cl.Close()
	})
	return cl
}

func writeRemoteFile(t *testing.T, cl *sftp.Client, path, content string) {
	t.Helper()
	w, err := cl.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, content); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSFTPOverwriteFailureKeepsOriginal(t *testing.T) {
	for _, op := range []string{"Rename", "Setstat"} {
		t.Run(op, func(t *testing.T) {
			if op == "Rename" {
				if err := sftp.SetSFTPExtensions(); err != nil {
					t.Fatal(err)
				}
				defer sftp.SetSFTPExtensions("hardlink@openssh.com", "posix-rename@openssh.com", "statvfs@openssh.com")
			}
			h := sftp.InMemHandler()
			h.FileCmd = denyOperation{h.FileCmd, op}
			cl := newMemoryClient(t, h)
			target := "/original.txt"
			writeRemoteFile(t, cl, target, "original")
			src := filepath.Join(t.TempDir(), "original.txt")
			mustWrite(t, src, "new")
			p, err := BuildPlan(context.Background(), Upload, "server", vfs.NewLocal(), vfs.NewRemote(cl), []string{src}, "/")
			if err != nil {
				t.Fatal(err)
			}
			m := NewManagerWithOptions(1, op == "Rename")
			defer m.Close()
			res := waitJob(t, m, m.Start(p, PolicyOverwrite))
			if res.State != JobFailed {
				t.Fatalf("expected failed overwrite, got %#v", res)
			}
			if got := readRemote(t, &sftpsession.Session{Client: cl}, target); got != "original" {
				t.Errorf("old content lost: %q", got)
			}
			if entries, err := cl.ReadDir("/"); err != nil || len(entries) != 1 {
				t.Errorf("after failed overwrite: %v, %v", entries, err)
			}
		})
	}
}

type pausedFileReader struct {
	sftp.FileReader
	started, release chan struct{}
}

func (h pausedFileReader) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	a, err := h.FileReader.Fileread(r)
	if err != nil {
		return nil, err
	}
	return pausedRead{a, h.started, h.release}, nil
}

type pausedRead struct {
	io.ReaderAt
	started, release chan struct{}
}

func (r pausedRead) ReadAt(b []byte, off int64) (int, error) {
	select {
	case r.started <- struct{}{}:
	default:
	}
	<-r.release
	return r.ReaderAt.ReadAt(b, off)
}

func TestCancelBlockedSFTPRead(t *testing.T) {
	h := sftp.InMemHandler()
	a := pausedFileReader{h.FileGet, make(chan struct{}, 1), make(chan struct{})}
	h.FileGet = a
	cl := newMemoryClient(t, h)
	writeRemoteFile(t, cl, "/download.txt", "content")
	root := t.TempDir()
	p, err := BuildPlan(t.Context(), Download, "server", vfs.NewRemote(cl), vfs.NewLocal(), []string{"/download.txt"}, root)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(1)
	defer m.Close()
	id := m.Start(p, PolicyOverwrite)
	select {
	case <-a.started:
	case <-time.After(time.Second):
		close(a.release)
		t.Fatal("no read")
	}
	m.Cancel(id)
	// Bound this check so a blocked queue can be released and the test can exit.
	deadline := time.Now().Add(time.Second)
	for m.ActiveCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if m.ActiveCount() != 0 {
		t.Errorf("1s after Cancel: %v, still waiting for SFTP response", m.Snapshot()[0].State)
	}
	close(a.release)
	if info := waitJob(t, m, id); info.State != JobCanceled || info.Failed != 0 {
		t.Errorf("canceled job: %#v", info)
	}
	assertNoTemp(t, root)
}

type pausedFileWriter struct {
	sftp.FileWriter
	started, release chan struct{}
}

func (h pausedFileWriter) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	w, err := h.FileWriter.Filewrite(r)
	if err != nil {
		return nil, err
	}
	return pausedWrite{w, h.started, h.release}, nil
}

type pausedWrite struct {
	io.WriterAt
	started, release chan struct{}
}

func (w pausedWrite) WriteAt(b []byte, off int64) (int, error) {
	select {
	case w.started <- struct{}{}:
	default:
	}
	<-w.release
	return w.WriterAt.WriteAt(b, off)
}

func TestCancelBlockedSFTPWrite(t *testing.T) {
	h := sftp.InMemHandler()
	a := pausedFileWriter{h.FilePut, make(chan struct{}, 1), make(chan struct{})}
	h.FilePut = a
	cl := newMemoryClient(t, h)
	srcRoot, dstRoot, src, dst := setup(t)
	source := filepath.Join(srcRoot, "a.txt")
	p, err := BuildPlan(t.Context(), Upload, "server", src, vfs.NewRemote(cl), []string{source}, "/")
	if err != nil {
		t.Fatal(err)
	}
	next, err := BuildPlan(t.Context(), Download, "next", src, dst, []string{source}, dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(1)
	defer m.Close()
	id := m.Start(p, PolicyOverwrite)
	select {
	case <-a.started:
	case <-time.After(time.Second):
		close(a.release)
		t.Fatalf("upload did not start: %v", m.Snapshot())
	}
	nextID := m.Start(next, PolicyOverwrite)
	m.Cancel(id)
	deadline := time.Now().Add(time.Second)
	for m.ActiveCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if m.ActiveCount() != 0 {
		t.Errorf("queue blocked after cancellation: %v", m.Snapshot())
	}
	close(a.release)
	if info := waitJob(t, m, id); info.State != JobCanceled || info.Failed != 0 {
		t.Errorf("canceled job: %#v", info)
	}
	if info := waitJob(t, m, nextID); info.State != JobDone {
		t.Fatalf("next job: %#v", info)
	}
	assertFile(t, filepath.Join(dstRoot, "a.txt"), "hello")
	m.Close() // Wait for the unblocked remote write and cleanup.
	if entries, err := cl.ReadDir("/"); err != nil || len(entries) != 0 {
		t.Errorf("files left after canceled upload: %v, %v", entries, err)
	}
}
