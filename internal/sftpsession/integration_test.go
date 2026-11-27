package sftpsession

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"sshtui/internal/appconfig"
	"sshtui/internal/host"
	"sshtui/internal/openssh"
)

func TestIntegrationLocalSSHD(t *testing.T) {
	sshConfig := os.Getenv("SSHTUI_TEST_SSH_CONFIG")
	alias := os.Getenv("SSHTUI_TEST_SSH_ALIAS")
	if sshConfig == "" || alias == "" {
		t.Skip("set SSHTUI_TEST_SSH_CONFIG and SSHTUI_TEST_SSH_ALIAS to run")
	}
	cfg := appconfig.Config{
		SSHBinary:         "ssh",
		SSHConfig:         sshConfig,
		SSHConfigExplicit: true,
		SFTP: appconfig.SFTPConfig{
			ControlPersist: "2m",
		},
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

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	sess, err := Open(ctx, mgr, entry)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	home, err := sess.Client.RealPath(".")
	if err != nil {
		t.Fatal(err)
	}
	if home == "" {
		t.Fatal("empty remote home")
	}
	if _, err := sess.Client.ReadDir(home); err != nil {
		t.Fatal(err)
	}

	dir := home + "/.sshtui-integration-" + time.Now().Format("150405")
	if err := sess.Client.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	defer sess.Client.RemoveAll(dir)
	f, err := sess.Client.Create(dir + "/hello.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("hello sftp")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	remote, err := sess.Client.Open(dir + "/hello.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(remote)
	if err != nil {
		t.Fatal(err)
	}
	_ = remote.Close()
	if string(data) != "hello sftp" {
		t.Fatalf("content = %q", data)
	}
}
