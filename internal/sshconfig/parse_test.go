package sshconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func testLoader(t *testing.T, config string, extra map[string]string) Loader {
	t.Helper()
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	root := filepath.Join(sshDir, "config")
	writeTestFile(t, root, config)
	for name, content := range extra {
		writeTestFile(t, filepath.Join(sshDir, name), content)
	}
	return Loader{Path: root, SSHConfigDir: sshDir, Home: home}
}

func byAlias(t *testing.T, result Result) map[string]ResolvedHost {
	t.Helper()
	out := make(map[string]ResolvedHost)
	for _, h := range result.Hosts {
		out[h.Alias] = h
	}
	return out
}

func TestLoadIncludeAndFirstMatch(t *testing.T) {
	loader := testLoader(t, `Include config.d/*
Host *
    User root

Host prod
    HostName 10.0.0.5
    IdentityFile "~/keys/prod key"
    ProxyJump bastion
`, map[string]string{
		"config.d/extra": `Host staging
    HostName 10.0.0.6
    User app
`,
	})

	result, err := loader.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Hosts) != 2 {
		t.Fatalf("hosts = %d, want 2: %#v", len(result.Hosts), result.Hosts)
	}
	hosts := byAlias(t, result)

	staging := hosts["staging"]
	if staging.User != "app" {
		t.Errorf("staging user = %q, want app", staging.User)
	}
	if staging.HostName != "10.0.0.6" {
		t.Errorf("staging hostname = %q", staging.HostName)
	}

	prod := hosts["prod"]
	// Host * appears before Host prod, so its User wins.
	if prod.User != "root" {
		t.Errorf("prod user = %q, want root (first match wins)", prod.User)
	}
	if prod.HostName != "10.0.0.5" {
		t.Errorf("prod hostname = %q", prod.HostName)
	}
	if prod.ProxyJump != "bastion" {
		t.Errorf("prod proxyjump = %q", prod.ProxyJump)
	}
	if len(prod.IdentityFiles) != 1 || prod.IdentityFiles[0] != "~/keys/prod key" {
		t.Errorf("identity files = %#v", prod.IdentityFiles)
	}
}

func TestMultipleAliasesAndQuotedInclude(t *testing.T) {
	loader := testLoader(t, `Include "config.d/my hosts"
Host a b
    User deploy
    IdentityFile "~/keys/id with space"
`, map[string]string{
		"config.d/my hosts": "Host included\n    User inc\n",
	})

	result, err := loader.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Hosts) != 3 {
		t.Fatalf("hosts = %d, want 3: %#v", len(result.Hosts), result.Hosts)
	}
	hosts := byAlias(t, result)
	for _, alias := range []string{"a", "b"} {
		h, ok := hosts[alias]
		if !ok {
			t.Fatalf("missing alias %q", alias)
		}
		if h.User != "deploy" {
			t.Errorf("%s user = %q, want deploy", alias, h.User)
		}
		if len(h.IdentityFiles) != 1 || h.IdentityFiles[0] != "~/keys/id with space" {
			t.Errorf("%s identity files = %#v", alias, h.IdentityFiles)
		}
	}
	if _, ok := hosts["included"]; !ok {
		t.Fatalf("quoted include was not loaded: %#v", hosts)
	}
}

func TestProxyCommandIsUnsupportedAndProxyJumpIsKept(t *testing.T) {
	loader := testLoader(t, `Host proxy
    ProxyCommand ssh jump -W %h:%p

Host jump
    ProxyJump bastion

Host disabled
    ProxyCommand none

Host normal
    HostName 10.0.0.9
`, nil)

	result, err := loader.Load()
	if err != nil {
		t.Fatal(err)
	}
	hosts := byAlias(t, result)

	if got := hosts["proxy"].Unsupported; got != "proxy-command" {
		t.Errorf("proxy unsupported = %q", got)
	}
	if got := hosts["jump"].ProxyJump; got != "bastion" {
		t.Errorf("proxy jump = %q", got)
	}
	if got := hosts["disabled"].Unsupported; got != "" {
		t.Errorf("ProxyCommand none should be supported, got %q", got)
	}
	if got := hosts["normal"].Unsupported; got != "" {
		t.Errorf("normal unsupported = %q", got)
	}
	found := false
	for _, warning := range result.Warnings {
		if strings.Contains(warning.Message, "ProxyCommand") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected ProxyCommand warning, got %#v", result.Warnings)
	}
}

func TestWildcardMatchDuplicateAndInvalidPort(t *testing.T) {
	loader := testLoader(t, `Host *.internal
    User root

Match all
    User ignored

Host dup
    User first
    Port nope

Host dup
    User second
`, nil)

	result, err := loader.Load()
	if err != nil {
		t.Fatal(err)
	}
	hosts := byAlias(t, result)
	if len(result.Hosts) != 1 {
		t.Fatalf("hosts = %#v, want only dup", result.Hosts)
	}
	dup := hosts["dup"]
	if dup.User != "first" {
		t.Errorf("duplicate alias user = %q, want first", dup.User)
	}
	if dup.Port != 22 {
		t.Errorf("invalid port = %d, want 22", dup.Port)
	}

	foundPortWarning := false
	foundMatchWarning := false
	for _, warning := range result.Warnings {
		if strings.Contains(warning.Message, "invalid Port") {
			foundPortWarning = true
		}
		if strings.Contains(warning.Message, "Match blocks") {
			foundMatchWarning = true
		}
	}
	if !foundPortWarning {
		t.Errorf("missing invalid Port warning: %#v", result.Warnings)
	}
	if !foundMatchWarning {
		t.Errorf("missing Match warning: %#v", result.Warnings)
	}
}

func TestIncludeCycleAndMissingRoot(t *testing.T) {
	loader := testLoader(t, `Include a
`, map[string]string{
		"a": `Include b
Host one
`,
		"b": `Include a
Host two
`,
	})
	result, err := loader.Load()
	if err != nil {
		t.Fatal(err)
	}
	hosts := byAlias(t, result)
	if _, ok := hosts["one"]; !ok {
		t.Errorf("missing one: %#v", hosts)
	}
	if _, ok := hosts["two"]; !ok {
		t.Errorf("missing two: %#v", hosts)
	}
	foundCycle := false
	for _, warning := range result.Warnings {
		if strings.Contains(warning.Message, "cycle") {
			foundCycle = true
		}
	}
	if !foundCycle {
		t.Errorf("missing cycle warning: %#v", result.Warnings)
	}

	missing := Loader{
		Path:         filepath.Join(t.TempDir(), "nope"),
		SSHConfigDir: t.TempDir(),
		Home:         t.TempDir(),
	}
	missingResult, err := missing.Load()
	if err != nil {
		t.Fatalf("missing root should not be fatal: %v", err)
	}
	if len(missingResult.Warnings) == 0 {
		t.Fatal("expected missing config warning")
	}
}

func TestConditionalIncludeScopeAndOrdering(t *testing.T) {
	loader := testLoader(t, `Host web
    HostName 10.0.0.10
    Include config.d/web_common
    User after_include

Host db
    HostName 10.0.0.20

Match host db
    Include config.d/match_ignored
`, map[string]string{
		"config.d/web_common": `User from_include
Port 2222

Host unreachable_other
    HostName 10.0.0.99
`,
		"config.d/match_ignored": `Host from_match
    HostName 10.0.0.88
`,
	})

	result, err := loader.Load()
	if err != nil {
		t.Fatal(err)
	}
	hosts := byAlias(t, result)
	// web_common appears BEFORE "User after_include", so from_include wins for web.
	if got := hosts["web"].User; got != "from_include" {
		t.Errorf("web user = %q, want from_include", got)
	}
	if got := hosts["web"].Port; got != 2222 {
		t.Errorf("web port = %d, want 2222", got)
	}
	// Conditional Include inside Host web must NOT pollute Host db.
	if got := hosts["db"].User; got == "from_include" {
		t.Errorf("db user should not inherit conditional Include from Host web")
	}
	if got := hosts["db"].Port; got != 22 {
		t.Errorf("db port = %d, want 22", got)
	}
	// Host inside Host web conditional Include that does not match web must not be extracted.
	if _, ok := hosts["unreachable_other"]; ok {
		t.Errorf("unreachable_other should not be extracted from conditional Include")
	}
	// Include inside Match block must be ignored.
	if _, ok := hosts["from_match"]; ok {
		t.Errorf("from_match should not be loaded from Match block")
	}
}

func TestIncludeUnderWildcardHostStillExtractsAliases(t *testing.T) {
	loader := testLoader(t, `Host *
    ServerAliveInterval 60

Include config.d/hosts
`, map[string]string{
		"config.d/hosts": `Host app1
    HostName 10.0.1.1
    User ubuntu
`,
	})

	result, err := loader.Load()
	if err != nil {
		t.Fatal(err)
	}
	hosts := byAlias(t, result)
	if h, ok := hosts["app1"]; !ok || h.User != "ubuntu" || h.HostName != "10.0.1.1" {
		t.Fatalf("app1 = %#v, ok=%v", h, ok)
	}
}

func TestCaseSensitiveMatchBracketsUnquoteAndComments(t *testing.T) {
	loader := testLoader(t, `Host Prod
    HostName 10.0.0.1
    User upper # trailing comment
    IdentityFile ~/keys/key#1
    IdentityFile "~/keys/dir\\name\"quoted"

Host prod
    HostName 10.0.0.2
    User lower

Host [::1]
    HostName ::1
    Port 2222
`, nil)

	result, err := loader.Load()
	if err != nil {
		t.Fatal(err)
	}
	hosts := byAlias(t, result)
	if hosts["Prod"].User != "upper" || hosts["prod"].User != "lower" {
		t.Fatalf("case-sensitive resolution broken: Prod=%#v prod=%#v", hosts["Prod"], hosts["prod"])
	}
	if len(hosts["Prod"].IdentityFiles) != 2 ||
		hosts["Prod"].IdentityFiles[0] != "~/keys/key#1" ||
		hosts["Prod"].IdentityFiles[1] != `~/keys/dir\name"quoted` {
		t.Fatalf("identity files = %#v", hosts["Prod"].IdentityFiles)
	}
	if h, ok := hosts["[::1]"]; !ok || h.Port != 2222 {
		t.Fatalf("bracket host = %#v, ok=%v", h, ok)
	}
}

func TestSymlinkIncludeCycleDetectedImmediately(t *testing.T) {
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	root := filepath.Join(sshDir, "config")
	target := filepath.Join(sshDir, "real.conf")
	link := filepath.Join(sshDir, "link.conf")
	writeTestFile(t, root, "Include real.conf\n")
	writeTestFile(t, target, "Host one\nInclude link.conf\n")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	loader := Loader{Path: root, SSHConfigDir: sshDir, Home: home}
	result, err := loader.Load()
	if err != nil {
		t.Fatal(err)
	}
	foundCycle := false
	for _, w := range result.Warnings {
		if strings.Contains(w.Message, "cycle") {
			foundCycle = true
		}
		if strings.Contains(w.Message, "depth") {
			t.Errorf("symlink cycle should trigger cycle warning, not depth exceeded: %#v", result.Warnings)
		}
	}
	if !foundCycle {
		t.Fatalf("expected cycle warning, got %#v", result.Warnings)
	}
}

func TestQuotedBackslash(t *testing.T) {
	loader := testLoader(t, `Host demo
    User "DOMAIN\alice"
    IdentityFile "~/keys/team\name"
`, nil)
	result, err := loader.Load()
	if err != nil {
		t.Fatal(err)
	}
	h := byAlias(t, result)["demo"]
	if h.User != `DOMAIN\alice` || len(h.IdentityFiles) != 1 || h.IdentityFiles[0] != `~/keys/team\name` {
		t.Errorf("literal backslashes changed: user=%q identity=%q", h.User, h.IdentityFiles)
	}
}
