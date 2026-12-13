package ui

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"sshtui/internal/appconfig"
	"sshtui/internal/host"
	"sshtui/internal/openssh"
	"sshtui/internal/sftpsession"
	"sshtui/internal/transfer"
	"sshtui/internal/vfs"
)

type slowSourceFS struct {
	*vfs.Local
	started chan struct{}
}

func (f *slowSourceFS) Open(ctx context.Context, name string) (io.ReadCloser, error) {
	return &slowRead{started: f.started}, nil
}

type slowRead struct{ started chan struct{} }

func (r *slowRead) Read(p []byte) (int, error) {
	select {
	case <-r.started:
	default:
		close(r.started)
	}
	time.Sleep(100 * time.Millisecond)
	return 0, io.EOF
}

func (*slowRead) Close() error { return nil }

func TestShutdownCleansPendingUpload(t *testing.T) {
	t.Run("quit", func(t *testing.T) { checkShutdown(t, false) })
	t.Run("close then quit", func(t *testing.T) { checkShutdown(t, true) })
}

func checkShutdown(t *testing.T, closeFirst bool) {
	server, err := exec.LookPath("sftp-server")
	if err != nil {
		for _, p := range []string{"/usr/libexec/sftp-server", "/usr/lib/openssh/sftp-server", "/usr/libexec/openssh/sftp-server"} {
			if _, err := os.Stat(p); err == nil {
				server = p
				break
			}
		}
	}
	if server == "" {
		t.Skip("requires local sftp-server")
	}
	ctx := context.Background()
	// Run the local SFTP subsystem through the normal session lifecycle.
	t.Setenv("TEST_SFTP_SERVER", server)
	cfg := appconfig.Defaults(t.TempDir())
	cfg.SSHBinary = filepath.Join(t.TempDir(), "ssh")
	if err := os.WriteFile(cfg.SSHBinary, []byte(`#!/bin/sh
for arg in "$@"; do
    case "$arg" in
        -O) exit 0 ;;
        -s) exec "$TEST_SFTP_SERVER" ;;
    esac
done
exit 1
`), 0700); err != nil {
		t.Fatal(err)
	}
	master, err := openssh.NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer master.CloseAll()
	sess, err := sftpsession.Open(ctx, master, host.Entry{Alias: "local-test"})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	dir := t.TempDir()
	src := &slowSourceFS{vfs.NewLocal(), make(chan struct{})}
	dst := vfs.NewRemote(sess.Client)
	p := &transfer.Plan{
		SrcFS: src, DstFS: dst, DstDir: dir, TotalFiles: 1, TotalBytes: 128,
		Entries: []transfer.Entry{{
			RelPath: "test.bin", SrcPath: "test.bin", DstPath: filepath.Join(dir, "test.bin"),
			Mode: 0o644, Size: 128,
		}},
	}
	m := transfer.NewManager(1)
	defer m.Close()
	m.Start(p, transfer.PolicyOverwrite)
	select {
	case <-src.started:
	case <-time.After(1500 * time.Millisecond):
		t.Fatalf("not started: %v", m.Snapshot())
	}
	model := testSFTPModel(t)
	model.sftp.transfers = m
	model.sftp.right.session = sess
	model.sftp.right.pane = newPane(dst, dir)
	if closeFirst {
		model.closeSFTPSession(false)
		if !model.sftp.closeConfirm {
			t.Fatal("expected confirmation for active upload")
		}
		model.closeSFTPSession(true)
		if model.sftp.transfers != nil || model.sftp.right.session != nil {
			t.Fatal("closed resources still active")
		}
	}
	model.Close()
	if job := m.Snapshot()[0]; job.State != transfer.JobCanceled {
		t.Errorf("shutdown did not wait for cancellation: %v", job)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Errorf("after session shutdown job=%v, leftover=%v", m.Snapshot()[0].State, files)
	}
}
