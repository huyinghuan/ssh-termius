package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"sshtui/internal/appconfig"
	"sshtui/internal/host"
	"sshtui/internal/sshconfig"
)

func testModel() Model {
	cfg := appconfig.Defaults("/home/test")
	m := New(cfg, sshconfig.Loader{}, nil, false)
	m.loading = false
	m.width = 100
	m.height = 30
	m.setEntries([]host.Entry{
		{Alias: "dev-a", HostName: "192.0.2.10", User: "alice", Port: 22},
		{Alias: "prod", HostName: "10.0.0.5", User: "deploy", Port: 2200},
		{Alias: "github.com", HostName: "github.com", User: "git", Port: 22, HiddenBy: host.HiddenGitProvider},
	}, "")
	return m
}

func press(m Model, key tea.Key) Model {
	updated, _ := m.Update(tea.KeyPressMsg(key))
	return updated.(Model)
}

func TestSearchAndTabs(t *testing.T) {
	m := testModel()
	if len(m.visible) != 2 {
		t.Fatalf("visible = %d, want 2", len(m.visible))
	}

	m = press(m, tea.Key{Code: '/', Text: "/"})
	if !m.searchFocused {
		t.Fatal("search should be focused")
	}
	m = press(m, tea.Key{Code: 'd', Text: "d"})
	m = press(m, tea.Key{Code: 'e', Text: "e"})
	m = press(m, tea.Key{Code: 'v', Text: "v"})
	if m.query != "dev" {
		t.Fatalf("query = %q", m.query)
	}
	if len(m.visible) != 1 || m.visible[0].Alias != "dev-a" {
		t.Fatalf("visible after query = %#v", m.visible)
	}
	m = press(m, tea.Key{Code: tea.KeyEsc})
	if m.query != "" || m.searchFocused {
		t.Fatalf("esc should clear search: %q %v", m.query, m.searchFocused)
	}

	m = press(m, tea.Key{Code: '2', Text: "2"})
	if m.activeTab != tabSFTP {
		t.Fatalf("active tab = %v, want SFTP", m.activeTab)
	}
	m = press(m, tea.Key{Code: 'q', Text: "q"})
	if m.activeTab != tabHosts {
		t.Fatalf("q should return to Hosts, got %v", m.activeTab)
	}
}

func TestHiddenToggle(t *testing.T) {
	m := testModel()
	if len(m.visible) != 2 {
		t.Fatalf("visible = %d", len(m.visible))
	}
	m = press(m, tea.Key{Code: 'a', Text: "a"})
	if len(m.visible) != 3 {
		t.Fatalf("visible after show hidden = %d, want 3", len(m.visible))
	}
	if !m.showHidden {
		t.Fatal("showHidden should be true")
	}
	m = press(m, tea.Key{Code: 'a', Text: "a"})
	if len(m.visible) != 2 {
		t.Fatalf("visible after hide = %d, want 2", len(m.visible))
	}
}

func TestRender(t *testing.T) {
	m := testModel()
	out := m.render()
	for _, want := range []string{"sshtui", "Hosts", "SFTP", "Transfers", "dev-a", "3 hosts"} {
		if !strings.Contains(out, want) {
			t.Errorf("render missing %q:\n%s", want, out)
		}
	}

	m.query = "zzz"
	m.rebuildVisible("")
	out = m.render()
	if !strings.Contains(out, "No hosts match") {
		t.Errorf("expected empty search state:\n%s", out)
	}
}

func TestHostCardsMultiplePerRow(t *testing.T) {
	m := testModel()
	m.width = 100
	m.height = 32
	if got := m.hostCardsPerRow(); got < 3 {
		t.Fatalf("cards per row = %d, want at least 3", got)
	}
	m.width = 80
	if got := m.hostCardsPerRow(); got < 3 {
		t.Fatalf("cards per row at 80 cols = %d, want at least 3", got)
	}
	m.width = 100
	m.setEntries([]host.Entry{
		{Alias: "dev-a", HostName: "192.0.2.10", User: "alice", Port: 22},
		{Alias: "prod-a", HostName: "203.0.113.20", User: "root", Port: 22},
		{Alias: "prod-b", HostName: "198.51.100.30", User: "root", Port: 22},
		{Alias: "prod", HostName: "10.0.0.5", User: "deploy", Port: 22},
		{Alias: "backup", HostName: "10.0.0.6", User: "deploy", Port: 22},
		{Alias: "db", HostName: "10.0.0.7", User: "postgres", Port: 22},
	}, "")
	out := m.render()
	if strings.Count(out, "╭") < 3 {
		t.Fatalf("expected a card grid with multiple cards:\n%s", out)
	}
	for _, want := range []string{"dev-a", "192.0.2.10", "alice", "prod-a", "prod-b"} {
		if !strings.Contains(out, want) {
			t.Errorf("card grid missing %q", want)
		}
	}

	before := m.cursor
	m = press(m, tea.Key{Code: tea.KeyRight})
	if m.cursor != before+1 {
		t.Errorf("right arrow cursor = %d, want %d", m.cursor, before+1)
	}
	m = press(m, tea.Key{Code: tea.KeyDown})
	if m.cursor != before+1+m.hostCardsPerRow() {
		t.Errorf("down arrow cursor = %d", m.cursor)
	}
}

func TestHostGroupsByConfigFileName(t *testing.T) {
	m := testModel()
	m.width = 100
	m.height = 40
	m.setEntries([]host.Entry{
		{Alias: "root1", HostName: "10.0.0.1", User: "root", SourceFile: "/home/u/.ssh/config"},
		{Alias: "work1", HostName: "10.0.0.2", User: "root", SourceFile: "/home/u/.ssh/config.d/work"},
		{Alias: "root2", HostName: "10.0.0.3", User: "root", SourceFile: "/home/u/.ssh/config"},
		{Alias: "home1", HostName: "10.0.0.4", User: "root", SourceFile: "/home/u/.ssh/config.d/home"},
		{Alias: "work2", HostName: "10.0.0.5", User: "root", SourceFile: "/tmp/work"},
	}, "")

	layout := m.buildHostLayout()
	var groups []string
	for _, line := range layout.lines {
		if line.part < 0 {
			groups = append(groups, line.group)
		}
	}
	if len(groups) != 3 || groups[0] != "config" || groups[1] != "work" || groups[2] != "home" {
		t.Fatalf("groups = %#v, want [config work home]", groups)
	}
	out := m.render()
	for _, want := range []string{"─ config", "─ work", "─ home", "root1", "work1", "work2"} {
		if !strings.Contains(out, want) {
			t.Errorf("grouped render missing %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "─ work ") != 1 {
		t.Errorf("same file name should share one group header:\n%s", out)
	}

	// Visual order across groups is: config[root1, root2], work[work1, work2], home[home1].
	// Right arrow must follow visual order rather than raw m.visible index order.
	m.cursor = 0 // root1
	m = press(m, tea.Key{Code: tea.KeyRight})
	if got := m.selectedAlias(); got != "root2" {
		t.Errorf("after right from root1, selected = %q, want root2", got)
	}
	m = press(m, tea.Key{Code: tea.KeyRight})
	if got := m.selectedAlias(); got != "work1" {
		t.Errorf("after second right, selected = %q, want work1", got)
	}
	m = press(m, tea.Key{Code: tea.KeyRight})
	if got := m.selectedAlias(); got != "work2" {
		t.Errorf("after third right, selected = %q, want work2", got)
	}
	m = press(m, tea.Key{Code: 'G', Text: "G"})
	if got := m.selectedAlias(); got != "home1" {
		t.Errorf("after G, selected = %q, want home1", got)
	}
	m = press(m, tea.Key{Code: 'g', Text: "g"})
	if got := m.selectedAlias(); got != "root1" {
		t.Errorf("after g, selected = %q, want root1", got)
	}
}

func TestSearchSupportsLeftRightAndModalsBlockTab(t *testing.T) {
	m := testModel()
	m.width = 100
	m.height = 24
	m.setEntries([]host.Entry{
		{Alias: "app-1", HostName: "10.0.0.1", User: "root"},
		{Alias: "app-2", HostName: "10.0.0.2", User: "root"},
		{Alias: "app-3", HostName: "10.0.0.3", User: "root"},
	}, "")

	// Search focused supports left/right across cards on the same row.
	m = press(m, tea.Key{Code: '/', Text: "/"})
	m = press(m, tea.Key{Code: 'a', Text: "a"})
	m = press(m, tea.Key{Code: tea.KeyRight})
	if got := m.selectedAlias(); got != "app-2" {
		t.Fatalf("right in search selected = %q, want app-2", got)
	}
	m = press(m, tea.Key{Code: tea.KeyLeft})
	if got := m.selectedAlias(); got != "app-1" {
		t.Fatalf("left in search selected = %q, want app-1", got)
	}
	m = press(m, tea.Key{Code: tea.KeyEsc})

	// Warnings modal scrolls and blocks Tab switching.
	m.warnings = make([]sshconfig.Warning, 20)
	for i := range m.warnings {
		m.warnings[i] = sshconfig.Warning{File: "config", Line: i + 1, Message: fmt.Sprintf("warn-%02d", i+1)}
	}
	m = press(m, tea.Key{Code: 'w', Text: "w"})
	if !m.showWarnings {
		t.Fatal("expected warnings view open")
	}
	m = press(m, tea.Key{Code: tea.KeyTab})
	if m.activeTab != tabHosts || !m.showWarnings {
		t.Fatalf("Tab must not escape warnings modal: tab=%v showWarnings=%v", m.activeTab, m.showWarnings)
	}
	m = press(m, tea.Key{Code: tea.KeyDown})
	if m.warningOffset != 1 {
		t.Fatalf("warningOffset = %d, want 1", m.warningOffset)
	}
	m = press(m, tea.Key{Code: tea.KeyEsc})
	m.quitConfirm = true
	m = press(m, tea.Key{Code: tea.KeyTab})
	if m.activeTab != tabHosts || !m.quitConfirm {
		t.Fatal("Tab must not escape quit confirmation")
	}
}

func TestKeyboardNavigationOnly(t *testing.T) {
	m := testSFTPModel(t)
	for _, tab := range []tabKind{tabHosts, tabSFTP, tabTransfers} {
		m.switchTab(tab)
		if m.View().MouseMode != tea.MouseModeNone {
			t.Fatalf("tab %d requested mouse tracking", tab)
		}
		before := m.render()
		for _, event := range []tea.Msg{
			tea.MouseClickMsg(tea.Mouse{X: 23, Y: 0, Button: tea.MouseLeft}),
			tea.MouseClickMsg(tea.Mouse{X: 85, Y: 5, Button: tea.MouseLeft}),
			tea.MouseWheelMsg(tea.Mouse{X: 85, Y: 5, Button: tea.MouseWheelDown}),
		} {
			updated, cmd := m.Update(event)
			m = updated.(Model)
			if cmd != nil || m.render() != before {
				t.Fatalf("unexpected response to %T on tab %d", event, tab)
			}
		}
	}
	m = press(m, tea.Key{Code: tea.KeyTab})
	if m.activeTab != tabHosts {
		t.Fatal("Tab should wrap to Hosts")
	}
	m = press(m, tea.Key{Code: tea.KeyTab, Mod: tea.ModShift})
	if m.activeTab != tabTransfers {
		t.Fatal("Shift+Tab should wrap to Transfers")
	}
}

func TestHostCardWithBadgeKeepsUniformBorderWidth(t *testing.T) {
	m := testModel()
	m.width = 80
	card := m.renderHostCard(host.Entry{
		Alias:     "very-long-production-host-alias",
		HostName:  "10.0.0.1",
		User:      "deploy",
		ProxyJump: "bastion",
	}, false)
	wantW := lipgloss.Width(card[0])
	for i, line := range card {
		if got := lipgloss.Width(line); got != wantW {
			t.Errorf("card line %d width = %d, want %d: %q", i, got, wantW, line)
		}
	}
}
