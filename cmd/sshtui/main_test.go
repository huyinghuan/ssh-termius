package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func captureStdout(t *testing.T, fn func() int) (int, string) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	code := fn()
	_ = w.Close()
	os.Stdout = orig
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	return code, buf.String()
}

func TestParseFlags(t *testing.T) {
	opts, err := parseFlags([]string{"--json", "--all", "--no-mouse"})
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	if !opts.json || !opts.list || !opts.all || !opts.noMouse {
		t.Fatalf("unexpected opts: %#v", opts)
	}
	if _, err := parseFlags([]string{"extra-positional"}); err == nil {
		t.Fatal("expected error for positional argument")
	}
}

func TestRunVersionAndListJSON(t *testing.T) {
	code, out := captureStdout(t, func() int { return run([]string{"--version"}) })
	if code != 0 || !strings.Contains(out, "sshtui "+version) {
		t.Fatalf("version code=%d out=%q", code, out)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))

	sshCfg := filepath.Join(home, "ssh_config")
	content := `Host prod
    HostName 10.0.0.5
    User deploy
    Port 2222
`
	if err := os.WriteFile(sshCfg, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	code, out = captureStdout(t, func() int { return run([]string{"--ssh-config", sshCfg, "--json"}) })
	if code != 0 {
		t.Fatalf("--json exited %d", code)
	}
	// Warnings must serialize as an empty JSON array [], never null.
	if strings.Contains(out, `"warnings": null`) {
		t.Fatalf("warnings should be [] not null:\n%s", out)
	}
	var parsed listOutput
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	if len(parsed.Hosts) != 1 || parsed.Hosts[0].Alias != "prod" || parsed.Hosts[0].Port != 2222 {
		t.Fatalf("unexpected hosts: %#v", parsed.Hosts)
	}
	if parsed.Warnings == nil || len(parsed.Warnings) != 0 {
		t.Fatalf("expected empty non-nil warnings slice, got %#v", parsed.Warnings)
	}

	code, table := captureStdout(t, func() int { return run([]string{"--ssh-config", sshCfg, "--list"}) })
	if code != 0 || !strings.Contains(table, "ALIAS") || !strings.Contains(table, "prod") {
		t.Fatalf("--list code=%d out=%q", code, table)
	}
}
