package openssh

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestMasterAndSFTPArgs(t *testing.T) {
	m := &Manager{
		sshBinary: "ssh",
		sshConfig: "/tmp/custom config",
		useConfig: true,
		persist:   "10m",
		dir:       "/tmp/sshtui-test-sockets",
		masters:   make(map[string]masterState),
	}
	args := m.masterArgs("prod", true)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"-F /tmp/custom config",
		"-M",
		"-S",
		"-T",
		"-o ControlPersist=10m",
		"-o RemoteCommand=none",
		"-o ClearAllForwardings=yes",
		"-o ForwardX11=no",
		"-o PermitLocalCommand=no",
		"-o RequestTTY=no",
		"-o BatchMode=yes",
		"-o LogLevel=ERROR",
		"-f -N -- prod",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("master args missing %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, " true") {
		t.Errorf("master args should not invoke remote true command: %s", joined)
	}
	if !strings.HasPrefix(m.Socket("prod"), filepath.Join("/tmp/sshtui-test-sockets")) {
		t.Errorf("socket path = %s", m.Socket("prod"))
	}

	interactiveArgs := strings.Join(m.masterArgs("prod", false), " ")
	if strings.Contains(interactiveArgs, "BatchMode=yes") || strings.Contains(interactiveArgs, "LogLevel=ERROR") {
		t.Errorf("interactive args should not force batch/error logging: %s", interactiveArgs)
	}

	sftpCmd, err := m.SFTPCommand("prod")
	if err != nil {
		t.Fatalf("SFTPCommand error: %v", err)
	}
	sftpArgs := strings.Join(sftpCmd.Args, " ")
	for _, want := range []string{
		"-S",
		"-T",
		"-o BatchMode=yes",
		"-o LogLevel=ERROR",
		"-o RemoteCommand=none",
		"-o ClearAllForwardings=yes",
		"-o ForwardX11=no",
		"-o PermitLocalCommand=no",
		"-o RequestTTY=no",
		"-s -- prod sftp",
	} {
		if !strings.Contains(sftpArgs, want) {
			t.Errorf("sftp args missing %q: %s", want, sftpArgs)
		}
	}
}

func TestManagerRejectsUnsafeAliases(t *testing.T) {
	m := &Manager{
		sshBinary: "ssh",
		persist:   "10m",
		dir:       t.TempDir(),
		masters:   make(map[string]masterState),
	}
	for _, bad := range []string{"", "   ", "-oProxyCommand=bad", "host name", "host\nname"} {
		if err := m.EnsureFast(bad); err == nil {
			t.Errorf("EnsureFast(%q) should fail", bad)
		}
		if _, err := m.InteractiveCommand(bad); err == nil {
			t.Errorf("InteractiveCommand(%q) should fail", bad)
		}
		if _, err := m.SFTPCommand(bad); err == nil {
			t.Errorf("SFTPCommand(%q) should fail", bad)
		}
		if m.Check(bad) {
			t.Errorf("Check(%q) should be false", bad)
		}
		if err := m.Close(bad); err == nil {
			t.Errorf("Close(%q) should fail", bad)
		}
	}
}

func TestEscapeControlPath(t *testing.T) {
	if got := escapeControlPath("/tmp/a%20b/test.sock"); got != "/tmp/a%%20b/test.sock" {
		t.Fatalf("escapeControlPath = %q", got)
	}
}
