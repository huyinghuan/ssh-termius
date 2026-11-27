package transfer

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"sshtui/internal/appconfig"
	"sshtui/internal/host"
	"sshtui/internal/openssh"
	"sshtui/internal/sftpsession"
	"sshtui/internal/vfs"
)

func TestSFTPIntegrationTransfer(t *testing.T) {
	sshConfig := os.Getenv("SSHTUI_TEST_SSH_CONFIG")
	alias := os.Getenv("SSHTUI_TEST_SSH_ALIAS")
	if sshConfig == "" || alias == "" {
		t.Skip("set SSHTUI_TEST_SSH_CONFIG and SSHTUI_TEST_SSH_ALIAS to run")
	}
	cfg := appconfig.Config{
		SSHBinary:         "ssh",
		SSHConfig:         sshConfig,
		SSHConfigExplicit: true,
		SFTP:              appconfig.SFTPConfig{ControlPersist: "2m", TransferWorkers: 2},
	}
	mgr, err := openssh.NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()
	entry := host.Entry{Alias: alias}
	if err := mgr.EnsureFast(alias); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := sftpsession.Open(ctx, mgr, entry)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	remoteRoot := "/tmp/sshtui-transfer-it-" + time.Now().Format("150405")
	if err := sess.Client.Mkdir(remoteRoot); err != nil {
		t.Fatal(err)
	}
	defer sess.Client.RemoveAll(remoteRoot)

	localSrc := t.TempDir()
	if err := os.MkdirAll(filepath.Join(localSrc, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(localSrc, "one.txt"), "one")
	mustWrite(t, filepath.Join(localSrc, "sub", "two.txt"), "two")
	localFS := vfs.NewLocal()
	remoteFS := vfs.NewRemote(sess.Client)

	plan, err := BuildPlan(context.Background(), Upload, alias, localFS, remoteFS, []string{localSrc}, remoteRoot)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(2)
	defer m.Close()
	info := waitJob(t, m, m.Start(plan, PolicyOverwrite))
	if info.State != JobDone {
		t.Fatalf("upload state=%s err=%s", info.State, info.Error)
	}
	if data := readRemote(t, sess, remoteRoot+"/"+filepath.Base(localSrc)+"/one.txt"); data != "one" {
		t.Fatalf("remote one = %q", data)
	}

	localDst := t.TempDir()
	plan, err = BuildPlan(context.Background(), Download, alias, remoteFS, localFS, []string{remoteRoot + "/" + filepath.Base(localSrc)}, localDst)
	if err != nil {
		t.Fatal(err)
	}
	m2 := NewManager(2)
	defer m2.Close()
	info = waitJob(t, m2, m2.Start(plan, PolicyOverwrite))
	if info.State != JobDone {
		t.Fatalf("download state=%s err=%s", info.State, info.Error)
	}
	assertFile(t, filepath.Join(localDst, filepath.Base(localSrc), "sub", "two.txt"), "two")
}

func readRemote(t *testing.T, sess *sftpsession.Session, path string) string {
	t.Helper()
	f, err := sess.Client.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
