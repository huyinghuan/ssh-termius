package launcher

import (
	"os/exec"
	"reflect"
	"testing"

	"sshtui/internal/appconfig"
)

func TestCommandBuildsArgs(t *testing.T) {
	l, err := New(appconfig.Config{
		SSHBinary:         "ssh",
		SSHConfig:         "/tmp/custom ssh config",
		SSHConfigExplicit: true,
		ExtraArgs:         []string{"-o", "ServerAliveInterval=30"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := l.Command("prod")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"ssh", "-F", "/tmp/custom ssh config", "-o", "ServerAliveInterval=30", "prod"}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("args = %#v, want %#v", cmd.Args, want)
	}
}

func TestCommandRejectsUnsafeAliases(t *testing.T) {
	l, err := New(appconfig.Config{SSHBinary: "ssh", SSHConfig: "/tmp/config"})
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"", "-oProxyCommand=bad", "host name", "host\nname"} {
		if _, err := l.Command(alias); err == nil {
			t.Errorf("alias %q should be rejected", alias)
		}
	}
}

func TestExitCode(t *testing.T) {
	if code, ok := ExitCode(nil); !ok || code != 0 {
		t.Fatalf("nil = %d, %v", code, ok)
	}
	err := exec.Command("sh", "-c", "exit 7").Run()
	code, ok := ExitCode(err)
	if !ok || code != 7 {
		t.Fatalf("exit code = %d, %v; err=%v", code, ok, err)
	}
}
