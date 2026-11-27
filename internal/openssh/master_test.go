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
	for _, want := range []string{"-F", "/tmp/custom config", "-M", "-S", "-o ControlPersist=10m", "-o BatchMode=yes", "-f prod true"} {
		if !strings.Contains(joined, want) {
			t.Errorf("master args missing %q: %s", want, joined)
		}
	}
	if !strings.HasPrefix(m.Socket("prod"), filepath.Join("/tmp/sshtui-test-sockets")) {
		t.Errorf("socket path = %s", m.Socket("prod"))
	}

	sftpArgs := strings.Join(m.SFTPCommand("prod").Args, " ")
	for _, want := range []string{"-S", "-T", "-o BatchMode=yes", "-s prod sftp"} {
		if !strings.Contains(sftpArgs, want) {
			t.Errorf("sftp args missing %q: %s", want, sftpArgs)
		}
	}
}
