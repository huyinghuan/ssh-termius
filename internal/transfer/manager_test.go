package transfer

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pkg/sftp"

	"sshtui/internal/vfs"
)

func setup(t *testing.T) (srcRoot, dstRoot string, src, dst *vfs.Local) {
	t.Helper()
	srcRoot = t.TempDir()
	dstRoot = t.TempDir()
	src = vfs.NewLocal()
	dst = vfs.NewLocal()
	mustWrite(t, filepath.Join(srcRoot, "a.txt"), "hello")
	writeTree(t, srcRoot)
	return
}

func writeTree(t *testing.T, root string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "dir", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "dir", "b.txt"), "world!")
	_ = os.Symlink(filepath.Join(root, "a.txt"), filepath.Join(root, "link.txt"))
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func waitJob(t *testing.T, m *Manager, id string) JobInfo {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, info := range m.Snapshot() {
			if info.ID != id {
				continue
			}
			if info.State == JobDone || info.State == JobFailed || info.State == JobCanceled {
				return info
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %s did not finish: %#v", id, m.Snapshot())
	return JobInfo{}
}

func TestBuildPlanAndCopy(t *testing.T) {
	srcRoot, dstRoot, src, dst := setup(t)
	ctx := context.Background()
	plan, err := BuildPlan(ctx, Upload, "test", src, dst, []string{
		filepath.Join(srcRoot, "a.txt"),
		filepath.Join(srcRoot, "dir"),
	}, dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	if plan.TotalFiles != 2 {
		t.Errorf("total files = %d, want 2", plan.TotalFiles)
	}
	if plan.TotalBytes != 11 {
		t.Errorf("total bytes = %d, want 11", plan.TotalBytes)
	}
	if len(plan.Warnings) != 0 {
		// The symlink is inside the selected tree and should be skipped.
		t.Logf("warnings: %#v", plan.Warnings)
	}

	m := NewManager(2)
	defer m.Close()
	id := m.Start(plan, PolicyOverwrite)
	info := waitJob(t, m, id)
	if info.State != JobDone {
		t.Fatalf("state = %s, error = %s", info.State, info.Error)
	}
	if info.DoneFiles != 2 || info.Failed != 0 {
		t.Errorf("job progress = %#v", info)
	}
	assertFile(t, filepath.Join(dstRoot, "a.txt"), "hello")
	assertFile(t, filepath.Join(dstRoot, "dir", "b.txt"), "world!")
	if stat, err := os.Stat(filepath.Join(dstRoot, "dir", "empty")); err != nil || !stat.IsDir() {
		t.Errorf("empty directory missing: %v", err)
	}
	assertNoTemp(t, dstRoot)
}

func TestConflictPolicies(t *testing.T) {
	srcRoot, dstRoot, src, dst := setup(t)
	dstDir := filepath.Join(dstRoot, "dir")
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(dstDir, "b.txt"), "old")

	ctx := context.Background()
	plan, err := BuildPlan(ctx, Upload, "test", src, dst, []string{filepath.Join(srcRoot, "dir")}, dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Conflicts) != 1 {
		t.Fatalf("conflicts = %#v, want 1", plan.Conflicts)
	}

	m := NewManager(1)
	defer m.Close()
	id := m.Start(plan, PolicySkip)
	info := waitJob(t, m, id)
	if info.State != JobDone || info.Skipped != 1 {
		t.Fatalf("skip job = %#v", info)
	}
	assertFile(t, filepath.Join(dstDir, "b.txt"), "old")

	m2 := NewManager(1)
	defer m2.Close()
	id = m2.Start(plan, PolicyRename)
	info = waitJob(t, m2, id)
	if info.State != JobDone || info.Failed != 0 {
		t.Fatalf("rename job = %#v", info)
	}
	assertFile(t, filepath.Join(dstDir, "b.txt"), "old")
	assertFile(t, filepath.Join(dstDir, "b (1).txt"), "world!")

	m3 := NewManager(1)
	defer m3.Close()
	id = m3.Start(plan, PolicyOverwrite)
	info = waitJob(t, m3, id)
	if info.State != JobDone || info.Failed != 0 {
		t.Fatalf("overwrite job = %#v", info)
	}
	assertFile(t, filepath.Join(dstDir, "b.txt"), "world!")
	assertNoTemp(t, dstRoot)
}

func TestSymlinkInSourceIsSkipped(t *testing.T) {
	srcRoot, dstRoot, src, dst := setup(t)
	plan, err := BuildPlan(context.Background(), Upload, "test", src, dst,
		[]string{filepath.Join(srcRoot, "link.txt")}, dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 0 {
		t.Errorf("symlink should not produce entries: %#v", plan.Entries)
	}
	if len(plan.Warnings) != 1 {
		t.Errorf("warnings = %#v", plan.Warnings)
	}
}

func TestDestinationTypeConflictFails(t *testing.T) {
	srcRoot, dstRoot, src, dst := setup(t)
	if err := os.MkdirAll(filepath.Join(dstRoot, "a.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	plan, err := BuildPlan(context.Background(), Upload, "test", src, dst,
		[]string{filepath.Join(srcRoot, "a.txt")}, dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(1)
	defer m.Close()
	id := m.Start(plan, PolicyOverwrite)
	info := waitJob(t, m, id)
	if info.State != JobFailed {
		t.Fatalf("state = %s, info = %#v", info.State, info)
	}
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(data) != want {
		t.Errorf("%s = %q, want %q", path, data, want)
	}
}

func assertNoTemp(t *testing.T, root string) {
	t.Helper()
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && len(d.Name()) >= 8 && d.Name()[:8] == ".sshtui-" {
			t.Errorf("temporary file left behind: %s", path)
		}
		return nil
	})
}

func TestDotfileRenameAndConcurrentRenameSafety(t *testing.T) {
	srcRoot := t.TempDir()
	dstRoot := t.TempDir()
	mustWrite(t, filepath.Join(srcRoot, ".gitignore"), "new-ignore")
	mustWrite(t, filepath.Join(dstRoot, ".gitignore"), "old-ignore")
	mustWrite(t, filepath.Join(srcRoot, "dup.txt"), "from-dup")
	mustWrite(t, filepath.Join(srcRoot, "dup (1).txt"), "from-dup-1")
	mustWrite(t, filepath.Join(dstRoot, "dup.txt"), "existing")

	src := vfs.NewLocal()
	dst := vfs.NewLocal()
	plan, err := BuildPlan(context.Background(), Upload, "test", src, dst, []string{
		filepath.Join(srcRoot, ".gitignore"),
		filepath.Join(srcRoot, "dup.txt"),
		filepath.Join(srcRoot, "dup (1).txt"),
	}, dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(4)
	defer m.Close()
	info := waitJob(t, m, m.Start(plan, PolicyRename))
	if info.State != JobDone || info.Failed != 0 {
		t.Fatalf("info = %#v", info)
	}
	assertFile(t, filepath.Join(dstRoot, ".gitignore"), "old-ignore")
	assertFile(t, filepath.Join(dstRoot, ".gitignore (1)"), "new-ignore")
	assertFile(t, filepath.Join(dstRoot, "dup.txt"), "existing")
	// Both dup.txt and dup (1).txt must survive as distinct files without clobbering each other.
	entries, err := os.ReadDir(dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dstRoot, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		found[string(data)] = true
	}
	if !found["from-dup"] || !found["from-dup-1"] {
		t.Fatalf("concurrent rename clobbered a file, found contents = %#v", found)
	}
}

func TestDirectoryFileCollisionRespectsPolicy(t *testing.T) {
	srcRoot, dstRoot, src, dst := setup(t)
	// Place a regular file at dstRoot/dir to collide with source directory dir/.
	mustWrite(t, filepath.Join(dstRoot, "dir"), "file-at-dir")

	plan, err := BuildPlan(context.Background(), Upload, "test", src, dst,
		[]string{filepath.Join(srcRoot, "dir")}, dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Conflicts) == 0 {
		t.Fatal("expected directory/file conflict")
	}

	mSkip := NewManager(1)
	defer mSkip.Close()
	info := waitJob(t, mSkip, mSkip.Start(plan, PolicySkip))
	if info.State != JobDone || info.Skipped != 1 || info.Failed != 0 {
		t.Fatalf("skip dir collision = %#v", info)
	}
	assertFile(t, filepath.Join(dstRoot, "dir"), "file-at-dir")

	mRename := NewManager(1)
	defer mRename.Close()
	info = waitJob(t, mRename, mRename.Start(plan, PolicyRename))
	if info.State != JobDone || info.Failed != 0 {
		t.Fatalf("rename dir collision = %#v", info)
	}
	assertFile(t, filepath.Join(dstRoot, "dir"), "file-at-dir")
	assertFile(t, filepath.Join(dstRoot, "dir (1)", "b.txt"), "world!")
}

func TestNonAtomicAndSelfCopyProtection(t *testing.T) {
	srcRoot := t.TempDir()
	dstRoot := t.TempDir()
	mustWrite(t, filepath.Join(srcRoot, "a.txt"), "payload")
	mustWrite(t, filepath.Join(srcRoot, "sub", "b.txt"), "nested")

	src := vfs.NewLocal()
	dst := vfs.NewLocal()

	// Directory copied into itself or subdirectory must fail.
	if _, err := BuildPlan(context.Background(), LeftToRight, "local", src, dst,
		[]string{filepath.Join(srcRoot, "sub")}, filepath.Join(srcRoot, "sub")); err == nil {
		t.Fatal("expected self-copy directory error")
	}

	// Non-atomic transfer writes directly and verifies size.
	plan, err := BuildPlan(context.Background(), Upload, "test", src, dst,
		[]string{filepath.Join(srcRoot, "a.txt")}, dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManagerWithOptions(1, false)
	defer m.Close()
	info := waitJob(t, m, m.Start(plan, PolicyOverwrite))
	if info.State != JobDone {
		t.Fatalf("non-atomic info = %#v", info)
	}
	assertFile(t, filepath.Join(dstRoot, "a.txt"), "payload")

	// Copying a file onto itself in non-atomic overwrite mode must not truncate it.
	selfPlan, err := BuildPlan(context.Background(), LeftToRight, "local", src, dst,
		[]string{filepath.Join(srcRoot, "a.txt")}, srcRoot)
	if err != nil {
		t.Fatal(err)
	}
	m2 := NewManagerWithOptions(1, false)
	defer m2.Close()
	info2 := waitJob(t, m2, m2.Start(selfPlan, PolicyOverwrite))
	if info2.State != JobDone {
		t.Fatalf("self-copy file info = %#v", info2)
	}
	assertFile(t, filepath.Join(srcRoot, "a.txt"), "payload")
}

func TestFinishedSpeedStaysStableAndCancelDoesNotMarkFailed(t *testing.T) {
	srcRoot := t.TempDir()
	dstRoot := t.TempDir()
	mustWrite(t, filepath.Join(srcRoot, "a.txt"), "hello world")

	src := vfs.NewLocal()
	dst := vfs.NewLocal()
	plan, err := BuildPlan(context.Background(), Upload, "test", src, dst,
		[]string{filepath.Join(srcRoot, "a.txt")}, dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(1)
	defer m.Close()
	id := m.Start(plan, PolicyOverwrite)
	info1 := waitJob(t, m, id)
	if info1.ETA != 0 {
		t.Errorf("completed job ETA = %v, want 0", info1.ETA)
	}
	time.Sleep(30 * time.Millisecond)
	snap := m.Snapshot()
	if snap[0].SpeedBps != info1.SpeedBps {
		t.Errorf("completed job SpeedBps changed over time: %v -> %v", info1.SpeedBps, snap[0].SpeedBps)
	}
	if m.CompletedCount() != 1 {
		t.Errorf("CompletedCount = %d, want 1", m.CompletedCount())
	}

	// Canceling a job blocked inside src.Read must interrupt cleanly and not mark Failed.
	blockR, blockW := io.Pipe()
	defer blockW.Close()
	blockingSrc := &blockingOpenFS{Local: vfs.NewLocal(), reader: blockR, started: make(chan struct{})}
	blockPlan := &Plan{
		Direction:  Upload,
		Host:       "slow",
		SrcFS:      blockingSrc,
		DstFS:      dst,
		SrcDir:     srcRoot,
		DstDir:     dstRoot,
		TotalFiles: 1,
		TotalBytes: 1024,
		Entries: []Entry{
			{RelPath: "slow.bin", SrcPath: filepath.Join(srcRoot, "slow.bin"), DstPath: filepath.Join(dstRoot, "slow.bin"), Size: 1024, Mode: 0o644},
		},
	}
	mCancel := NewManager(1)
	defer mCancel.Close()
	cid := mCancel.Start(blockPlan, PolicyOverwrite)
	<-blockingSrc.started
	mCancel.Cancel(cid)
	cinfo := waitJob(t, mCancel, cid)
	if cinfo.State != JobCanceled {
		t.Fatalf("canceled state = %s, want canceled", cinfo.State)
	}
	if cinfo.Failed != 0 || cinfo.Error != "" || cinfo.ETA != 0 {
		t.Fatalf("canceled job should have no failure/error/ETA: %#v", cinfo)
	}
	assertNoTemp(t, dstRoot)
}

type blockingOpenFS struct {
	*vfs.Local
	reader  io.ReadCloser
	started chan struct{}
}

func (b *blockingOpenFS) Open(ctx context.Context, path string) (io.ReadCloser, error) {
	close(b.started)
	return b.reader, nil
}

type badNameFS struct {
	*vfs.Local
	evilDir string
}

func (b *badNameFS) List(ctx context.Context, dir string) ([]vfs.FileInfo, error) {
	if dir == b.evilDir {
		return []vfs.FileInfo{
			{Name: "../../escaped.txt", Path: filepath.Join(dir, "../../escaped.txt"), Size: 5, Mode: 0o644},
			{Name: "safe.txt", Path: filepath.Join(dir, "safe.txt"), Size: 4, Mode: 0o644},
		}, nil
	}
	return b.Local.List(ctx, dir)
}

func TestBuildPlanRejectsUnsafeRemoteNames(t *testing.T) {
	srcRoot := t.TempDir()
	dstRoot := t.TempDir()
	evilDir := filepath.Join(srcRoot, "dir")
	mustWrite(t, filepath.Join(evilDir, "safe.txt"), "good")

	src := &badNameFS{Local: vfs.NewLocal(), evilDir: evilDir}
	dst := vfs.NewLocal()
	plan, err := BuildPlan(context.Background(), Download, "evil", src, dst, []string{evilDir}, dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	if plan.TotalFiles != 1 {
		t.Fatalf("TotalFiles = %d, want 1 (evil entry skipped)", plan.TotalFiles)
	}
	if len(plan.Warnings) == 0 {
		t.Fatal("expected warning for unsafe entry name")
	}
}

type failingStatFS struct {
	*vfs.Local
	err error
}

func (f *failingStatFS) Lstat(ctx context.Context, p string) (vfs.FileInfo, error) {
	return vfs.FileInfo{}, f.err
}

func TestUniqueDestinationDoesNotMaskErrors(t *testing.T) {
	j := &job{reserved: make(map[string]bool)}
	fs := &failingStatFS{Local: vfs.NewLocal(), err: errors.New("permission denied")}
	if _, err := j.uniqueDestination(context.Background(), fs, "/tmp/a.txt"); err == nil {
		t.Fatal("expected non-ErrNotExist error to propagate")
	}
}

type pipeRWC struct {
	io.ReadCloser
	io.WriteCloser
}

func (p pipeRWC) Close() error {
	_ = p.ReadCloser.Close()
	return p.WriteCloser.Close()
}

func newFileServer(t *testing.T) *vfs.Remote {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	srv, err := sftp.NewServer(pipeRWC{ReadCloser: c2sR, WriteCloser: s2cW})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve() }()
	client, err := sftp.NewClientPipe(s2cR, c2sW,
		sftp.UseConcurrentWrites(true),
		sftp.MaxConcurrentRequestsPerFile(16),
	)
	if err != nil {
		_ = srv.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = srv.Close()
		_ = s2cR.Close()
		_ = c2sW.Close()
		_ = client.Close()
	})
	return vfs.NewRemote(client)
}

func TestInProcessSFTPConcurrentPipeline(t *testing.T) {
	localFS := vfs.NewLocal()
	remoteFS := newFileServer(t)

	srcDir := t.TempDir()
	remoteDir := t.TempDir()
	dlDir := t.TempDir()

	payload := make([]byte, 512*1024)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	srcFile := filepath.Join(srcDir, "big.bin")
	if err := os.WriteFile(srcFile, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	planUp, err := BuildPlan(context.Background(), Upload, "mem-sftp", localFS, remoteFS, []string{srcFile}, remoteDir)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(2)
	defer m.Close()
	info := waitJob(t, m, m.Start(planUp, PolicyOverwrite))
	if info.State != JobDone || info.DoneBytes != int64(len(payload)) {
		t.Fatalf("upload info = %#v", info)
	}

	planDown, err := BuildPlan(context.Background(), Download, "mem-sftp", remoteFS, localFS,
		[]string{remoteFS.Join(remoteDir, "big.bin")}, dlDir)
	if err != nil {
		t.Fatal(err)
	}
	info = waitJob(t, m, m.Start(planDown, PolicyOverwrite))
	if info.State != JobDone || info.DoneBytes != int64(len(payload)) {
		t.Fatalf("download info = %#v", info)
	}
	got, err := os.ReadFile(filepath.Join(dlDir, "big.bin"))
	if err != nil || string(got) != string(payload) {
		t.Fatalf("round-trip mismatch: err=%v len=%d", err, len(got))
	}
}
