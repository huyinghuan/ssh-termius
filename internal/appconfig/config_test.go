package appconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaults(t *testing.T) {
	home := t.TempDir()
	cfg := Defaults(home)
	if cfg.SSHConfig != filepath.Join(home, ".ssh", "config") {
		t.Errorf("ssh config = %q", cfg.SSHConfig)
	}
	if !cfg.ReturnAfterConnect {
		t.Error("expected return-after-connect by default")
	}
	if !cfg.Filter.HideGitLike || !cfg.Filter.HideUserGit {
		t.Error("expected git filter defaults")
	}
	if len(cfg.Filter.GitDomains) == 0 {
		t.Error("expected git domains")
	}
}

func TestLoadOverrides(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "config.toml")
	content := `
ssh_config = "~/custom/ssh_config"
ssh_binary = "/usr/bin/ssh"
sort = "alpha"
return_after_connect = false
extra_args = ["-o", "ServerAliveInterval=15"]

[filter]
hide_git_like = true
hide_user_git = false
git_domains = ["example.com"]
force_show = ["prod-*"]

[sftp]
transfer_workers = 99
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SSHConfig != filepath.Join(home, "custom/ssh_config") {
		t.Errorf("ssh config = %q", cfg.SSHConfig)
	}
	if !cfg.SSHConfigExplicit {
		t.Error("custom ssh_config should be explicit")
	}
	if cfg.Sort != "alpha" || cfg.ReturnAfterConnect {
		t.Errorf("unexpected config: %#v", cfg)
	}
	if cfg.Filter.HideUserGit {
		t.Error("hide_user_git should be false")
	}
	if len(cfg.Filter.GitDomains) != 1 || cfg.Filter.GitDomains[0] != "example.com" {
		t.Errorf("domains = %#v", cfg.Filter.GitDomains)
	}
	if cfg.SFTP.TransferWorkers != 4 {
		t.Errorf("workers should be clamped to 4, got %d", cfg.SFTP.TransferWorkers)
	}
}

func TestMissingFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	cfg, err := Load("", "")
	if err != nil {
		t.Fatalf("missing default config should not fail: %v", err)
	}
	if cfg.SSHBinary != "ssh" {
		t.Errorf("ssh binary = %q", cfg.SSHBinary)
	}

	if _, err := Load(filepath.Join(home, "missing.toml"), ""); err == nil {
		t.Fatal("explicit missing config should fail")
	}
}

func TestExpandHome(t *testing.T) {
	home := "/users/test"
	cases := map[string]string{
		"~":             home,
		"~/a":           filepath.Join(home, "a"),
		"/absolute":     "/absolute",
		"relative/path": "relative/path",
	}
	for in, want := range cases {
		if got := ExpandHome(in, home); got != want {
			t.Errorf("ExpandHome(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidationAndUnknownFields(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	badUnknown := filepath.Join(home, "unknown.toml")
	if err := os.WriteFile(badUnknown, []byte("bogus_key = true\n[sftp]\nother = 42\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(badUnknown, ""); err == nil || !strings.Contains(err.Error(), "bogus_key") || !strings.Contains(err.Error(), "sftp.other") {
		t.Errorf("expected both unknown TOML keys in error, got %v", err)
	}

	badConflict := filepath.Join(home, "conflict.toml")
	if err := os.WriteFile(badConflict, []byte("[sftp]\nconflict = \"overwite\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(badConflict, ""); err == nil {
		t.Error("expected error for invalid sftp.conflict")
	}

	badPersist := filepath.Join(home, "persist.toml")
	if err := os.WriteFile(badPersist, []byte("[sftp]\ncontrol_persist = \"no\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(badPersist, ""); err == nil {
		t.Error("expected error for invalid sftp.control_persist")
	}

	goodPersist := filepath.Join(home, "good.toml")
	content := "ssh_config = \"" + filepath.Join(home, ".ssh") + "//config\"\n[sftp]\ncontrol_persist = \"1h30m\"\nconflict = \"rename\"\n"
	if err := os.WriteFile(goodPersist, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(goodPersist, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.SSHConfigExplicit {
		t.Error("cleaned default ssh_config path should not be marked explicit")
	}
	if cfg.SFTP.ControlPersist != "1h30m" || cfg.SFTP.Conflict != "rename" {
		t.Fatalf("unexpected sftp config: %#v", cfg.SFTP)
	}
}

func TestValidControlPersist(t *testing.T) {
	for _, valid := range []string{"yes", "YES", "10m", "600", "1h30m", "2d", "1w", "45s"} {
		if !ValidControlPersist(valid) {
			t.Errorf("ValidControlPersist(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{"", "no", "0", "0m", "-5m", "10x", "10m -o Foo=bar", "abc"} {
		if ValidControlPersist(invalid) {
			t.Errorf("ValidControlPersist(%q) = true, want false", invalid)
		}
	}
}
