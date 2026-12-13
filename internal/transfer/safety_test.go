package transfer

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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
	mustWrite(t, filepath.Join(srcRoot, "dir", "empty", "nested.txt"), "nested")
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
	if result.State != JobFailed || result.Failed != 2 || result.DoneFiles != 2 ||
		result.Skipped != 0 || result.Percent != 0 || !strings.Contains(result.Error, "mkdir dir") {
		t.Fatalf("expected directory failure and two blocked files, got %#v", result)
	}
	skipped := waitJob(t, m, m.Start(p, PolicySkip))
	if skipped.State != JobDone || skipped.Skipped != 2 || skipped.Failed != 0 || skipped.Percent != 100 {
		t.Fatalf("expected intentional skips, got %#v", skipped)
	}
	// A plan containing only empty files calculates progress by file count.
	emptyDir := filepath.Join(srcRoot, "empty")
	mustWrite(t, filepath.Join(emptyDir, "zero.txt"), "")
	mustWrite(t, filepath.Join(dstRoot, "empty"), "conflict")
	empty, err := BuildPlan(t.Context(), Download, "a", src, dst, []string{emptyDir}, dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	if got := waitJob(t, m, m.Start(empty, PolicyOverwrite)); got.Failed != 1 || got.Percent != 0 {
		t.Errorf("blocked empty file counted as complete: %#v", got)
	}
	if files, err := os.ReadDir(original); err != nil || len(files) != 0 {
		t.Errorf("destination symlink followed: %v, %v", files, err)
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
				// pkg/sftp exposes a process-wide setter with no getter. Isolate
				// the server that advertises no extensions in its own process.
				if os.Getenv("SSHTUI_TEST_NO_EXTENSIONS") != "1" {
					cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run="+t.Name())
					cmd.Env = append(os.Environ(), "SSHTUI_TEST_NO_EXTENSIONS=1")
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("server without extensions: %v\n%s", err, out)
					}
					return
				}
				if err := sftp.SetSFTPExtensions(); err != nil {
					t.Fatal(err)
				}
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

type observeRemoval struct {
	sftp.FileCmder
	removed chan string
}

func (h observeRemoval) Filecmd(r *sftp.Request) error {
	if r.Method == "Remove" {
		h.removed <- r.Filepath
	}
	return h.FileCmder.Filecmd(r)
}

func TestCancelBlockedSFTPWrite(t *testing.T) {
	for _, atomic := range []bool{false, true} {
		name := "atomic"
		if !atomic {
			name = "direct"
		}
		t.Run(name, func(t *testing.T) {
			// Independent sessions can upload to the same underlying directory.
			h := sftp.InMemHandler()
			retry := newMemoryClient(t, h)
			a := pausedFileWriter{h.FilePut, make(chan struct{}, 1), make(chan struct{})}
			h.FilePut = a
			removed := make(chan string, 2)
			h.FileCmd = observeRemoval{h.FileCmd, removed}
			slow := newMemoryClient(t, h)
			m := NewManagerWithOptions(1, atomic)
			defer m.Close()
			resume := sync.OnceFunc(func() { close(a.release) })
			defer resume()

			upload := func(client *sftp.Client, data string) string {
				source := filepath.Join(t.TempDir(), "a.txt")
				mustWrite(t, source, data)
				p, err := BuildPlan(t.Context(), Upload, "server", vfs.NewLocal(), vfs.NewRemote(client), []string{source}, "/")
				if err != nil {
					t.Fatal(err)
				}
				return m.Start(p, PolicyOverwrite)
			}
			id := upload(slow, "old")
			select {
			case <-a.started:
			case <-time.After(time.Second):
				t.Fatalf("upload did not start: %v", m.Snapshot())
			}
			if _, err := retry.Lstat("/a.txt"); !os.IsNotExist(err) {
				t.Fatalf("partial file visible before commit: %v", err)
			}
			m.Cancel(id)
			next := upload(retry, "new")
			if info := waitJob(t, m, id); info.State != JobCanceled || info.Failed != 0 {
				t.Errorf("canceled job: %#v", info)
			}
			if info := waitJob(t, m, next); info.State != JobDone {
				t.Fatalf("retry: %#v", info)
			}
			select {
			case path := <-removed:
				t.Fatalf("removed %q during outstanding write", path)
			default:
			}
			resume()
			m.Close()
			if got := readRemote(t, &sftpsession.Session{Client: retry}, "/a.txt"); got != "new" {
				t.Errorf("retry content lost: %q", got)
			}
			if entries, err := retry.ReadDir("/"); err != nil || len(entries) != 1 {
				t.Errorf("after retry: %v, %v", entries, err)
			}
		})
	}
}

type pausedStat struct {
	sftp.FileLister
	started, release chan struct{}
}

func (h pausedStat) Lstat(r *sftp.Request) (sftp.ListerAt, error) {
	close(h.started)
	<-h.release
	return h.FileLister.(sftp.LstatFileLister).Lstat(r)
}

func TestCancelBlockedSFTPStat(t *testing.T) {
	h := sftp.InMemHandler()
	pause := pausedStat{h.FileList, make(chan struct{}), make(chan struct{})}
	h.FileList = pause
	cl := newMemoryClient(t, h)
	srcRoot, dstRoot, src, dst := setup(t)
	file := filepath.Join(srcRoot, "a.txt")
	next, err := BuildPlan(t.Context(), Download, "next", src, dst, []string{file}, dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	first := &Plan{SrcFS: src, DstFS: vfs.NewRemote(cl), DstDir: "/", TotalFiles: 1, TotalBytes: 5,
		Entries: []Entry{{SrcPath: file, DstPath: "/a.txt", RelPath: "a.txt", Size: 5}}}
	m := NewManager(1)
	defer m.Close()
	defer close(pause.release)
	id := m.Start(first, PolicyOverwrite)
	select {
	case <-pause.started:
	case <-time.After(time.Second):
		t.Fatal("Lstat did not start")
	}
	second := m.Start(next, PolicyOverwrite)
	m.Cancel(id)
	if got := waitJob(t, m, second); got.State != JobDone {
		t.Fatalf("queue stalled: %#v", got)
	}
	if got := waitJob(t, m, id); got.State != JobCanceled || got.Failed != 0 {
		t.Fatalf("canceled job: %#v", got)
	}
	assertFile(t, filepath.Join(dstRoot, "a.txt"), "hello")
}

type pausedRename struct {
	*vfs.Remote
	started, release chan struct{}
}

func (r *pausedRename) Rename(_ context.Context, from, to string) error {
	close(r.started)
	<-r.release
	// Simulate a request already dispatched to the server.
	return r.Remote.Rename(context.Background(), from, to)
}

func TestCancelCannotOvertakePendingRename(t *testing.T) {
	srcRoot, root, src, _ := setup(t)
	slow := &pausedRename{newFileServer(t), make(chan struct{}), make(chan struct{})}
	p, err := BuildPlan(t.Context(), Upload, "server", src, slow, []string{filepath.Join(srcRoot, "a.txt")}, root)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(1)
	defer m.Close()
	resume := sync.OnceFunc(func() { close(slow.release) })
	defer resume()
	id := m.Start(p, PolicyOverwrite)
	select {
	case <-slow.started:
	case <-time.After(time.Second):
		t.Fatal("rename did not start")
	}
	m.Cancel(id)
	p.DstFS = newFileServer(t)
	mustWrite(t, filepath.Join(srcRoot, "a.txt"), "retry")
	if got := waitJob(t, m, m.Start(p, PolicyOverwrite)); got.State != JobFailed || !strings.Contains(got.Error, "still pending") {
		t.Fatalf("retry must wait for outstanding rename: %#v", got)
	}
	resume()
	m.Close()
	assertFile(t, filepath.Join(root, "a.txt"), "hello")
	assertNoTemp(t, root)
}

type replacedTarget struct{ *vfs.Local }

func (fs replacedTarget) Lstat(ctx context.Context, name string) (vfs.FileInfo, error) {
	info, err := fs.Local.Lstat(ctx, name)
	if err == nil {
		info.IsSymlink = true
	}
	return info, err
}

func TestVerificationReportsWrongTypeDespiteMatchingSize(t *testing.T) {
	srcRoot, root, src, dst := setup(t)
	p, err := BuildPlan(t.Context(), Download, "server", src, replacedTarget{dst}, []string{filepath.Join(srcRoot, "a.txt")}, root)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(1)
	defer m.Close()
	if got := waitJob(t, m, m.Start(p, PolicyOverwrite)); got.State != JobFailed || !strings.Contains(got.Error, "not a regular file") {
		t.Fatalf("wrong verification failure: %#v", got)
	}
	assertNoTemp(t, root)
}
