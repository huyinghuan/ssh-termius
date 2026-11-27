package transfer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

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
