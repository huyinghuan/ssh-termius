package host

import "testing"

func testEntries() []Entry {
	return []Entry{
		{Alias: "github.com", HostName: "github.com", User: "git", Port: 22},
		{Alias: "ssh.github.com", HostName: "ssh.github.com", User: "root", Port: 22},
		{Alias: "git.internal", HostName: "36.155.14.178", User: "root", Port: 60022},
		{Alias: "foo", HostName: "10.0.0.1", User: "git", Port: 22},
		{Alias: "forced", HostName: "10.0.0.2", User: "deploy", Port: 22},
		{Alias: "proxy", HostName: "10.0.0.3", User: "root", Port: 22, Unsupported: "proxy-command"},
	}
}

func TestApplyGitFilter(t *testing.T) {
	rules := Rules{
		HideGitLike: true,
		HideUserGit: true,
		GitDomains:  []string{"github.com", "gitlab.com"},
		ForceHide:   []string{"forced"},
	}
	entries := Apply(testEntries(), rules)
	byAlias := map[string]Entry{}
	for _, e := range entries {
		byAlias[e.Alias] = e
	}

	if byAlias["github.com"].HiddenBy != HiddenGitProvider {
		t.Errorf("github hiddenBy = %q", byAlias["github.com"].HiddenBy)
	}
	if byAlias["ssh.github.com"].HiddenBy != HiddenGitProvider {
		t.Errorf("subdomain hiddenBy = %q", byAlias["ssh.github.com"].HiddenBy)
	}
	if byAlias["foo"].HiddenBy != HiddenGitUser {
		t.Errorf("user git hiddenBy = %q", byAlias["foo"].HiddenBy)
	}
	if byAlias["git.internal"].HiddenBy != "" {
		t.Errorf("self-hosted git host should be visible, hiddenBy = %q", byAlias["git.internal"].HiddenBy)
	}
	if byAlias["forced"].HiddenBy != HiddenForced {
		t.Errorf("forced hiddenBy = %q", byAlias["forced"].HiddenBy)
	}
	if byAlias["proxy"].Unsupported != "proxy-command" {
		t.Errorf("proxy unsupported = %q", byAlias["proxy"].Unsupported)
	}
}

func TestVisibilityAndCounts(t *testing.T) {
	rules := Rules{
		HideGitLike: true,
		HideUserGit: true,
		GitDomains:  []string{"github.com"},
		ForceHide:   []string{"forced"},
	}
	entries := Apply(testEntries(), rules)

	if entries[0].Visible(false) {
		t.Error("hidden git host should not be visible")
	}
	if !entries[0].Visible(true) {
		t.Error("git host should become visible with showHidden")
	}
	if entries[4].Visible(true) {
		t.Error("force-hidden host must stay hidden")
	}
	if entries[5].Visible(true) {
		t.Error("unsupported host must stay hidden")
	}

	counts := Count(entries, false)
	if counts.Unsupported != 1 {
		t.Errorf("unsupported = %d", counts.Unsupported)
	}
	if counts.GitHidden != 3 {
		t.Errorf("git hidden = %d, want 3", counts.GitHidden)
	}
	if counts.Visible != 1 {
		t.Errorf("visible = %d, want 1", counts.Visible)
	}
}

func TestForceShowOverridesAutoFilter(t *testing.T) {
	rules := Rules{
		HideGitLike: true,
		HideUserGit: true,
		GitDomains:  []string{"github.com"},
		ForceShow:   []string{"github.com"},
	}
	entries := Apply(testEntries(), rules)
	if entries[0].HiddenBy != "" {
		t.Errorf("force_show should override git filter, got %q", entries[0].HiddenBy)
	}
}

func TestTargetAndSort(t *testing.T) {
	e := Entry{Alias: "prod", HostName: "10.0.0.5", Port: 22}
	if got := e.Target(); got != "10.0.0.5" {
		t.Errorf("target = %q", got)
	}
	e.Port = 60022
	if got := e.Target(); got != "10.0.0.5:60022" {
		t.Errorf("target = %q", got)
	}

	sorted := Sort([]Entry{{Alias: "z"}, {Alias: "A"}, {Alias: "m"}}, "alpha")
	if sorted[0].Alias != "A" || sorted[1].Alias != "m" || sorted[2].Alias != "z" {
		t.Errorf("sort alpha = %#v", sorted)
	}
	if got := Sort([]Entry{{Alias: "z"}, {Alias: "A"}}, "config"); got[0].Alias != "z" {
		t.Errorf("config sort changed order: %#v", got)
	}

	ipv6 := Entry{Alias: "v6", HostName: "2001:db8::1", Port: 2222}
	if got := ipv6.Target(); got != "[2001:db8::1]:2222" {
		t.Errorf("ipv6 target = %q, want [2001:db8::1]:2222", got)
	}
	ipv6Default := Entry{Alias: "v6", HostName: "2001:db8::1", Port: 22}
	if got := ipv6Default.Target(); got != "2001:db8::1" {
		t.Errorf("ipv6 default port target = %q, want 2001:db8::1", got)
	}
}
