package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"sshtui/internal/appconfig"
	"sshtui/internal/host"
	"sshtui/internal/sshconfig"
	"sshtui/internal/transfer"
	"sshtui/internal/vfs"
)

func testSFTPModel(t *testing.T) Model {
	t.Helper()
	localRoot := t.TempDir()
	remoteRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(localRoot, "local.prod-at"), []byte("local"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localRoot, ".hidden"), []byte("hidden"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(remoteRoot, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := appconfig.Defaults(t.TempDir())
	m := New(cfg, sshconfigLoaderForTest(), nil, false)
	m.loading = false
	m.width = 120
	m.height = 30
	m.activeTab = tabSFTP
	s := &sftpState{initialized: true, activePane: paneLeft}
	s.left = sftpSide{
		status: sideReady,
		host:   host.Entry{Alias: "test", HostName: "127.0.0.1", User: "alice", Port: 22},
		pane:   newPane(vfs.NewLocal(), localRoot),
	}
	s.right = sftpSide{
		status: sideReady,
		host:   host.Entry{Alias: "test2", HostName: "127.0.0.2", User: "alice", Port: 22},
		pane:   newPane(vfs.NewLocal(), remoteRoot),
	}
	s.left.pane.all, _ = s.left.pane.fs.List(context.Background(), localRoot)
	s.right.pane.all, _ = s.right.pane.fs.List(context.Background(), remoteRoot)
	s.left.pane.rebuild(false)
	s.right.pane.rebuild(false)
	m.sftp = s
	return m
}

func sshconfigLoaderForTest() sshconfig.Loader {
	return sshconfig.Loader{}
}

func TestSFTPRenderAndTabs(t *testing.T) {
	m := testSFTPModel(t)
	out := m.render()
	for _, want := range []string{"Hosts", "SFTP", "Transfers", "Left:", "Right:", "local.prod-at", "dir/"} {
		if !strings.Contains(out, want) {
			t.Errorf("render missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, ".hidden") {
		t.Error("hidden file should not be visible by default")
	}

	m.width = 70
	out = m.render()
	if strings.Contains(out, "Right: choose host") {
		t.Error("narrow layout should show a single pane")
	}

	m.sftp.showHidden = true
	m.sftp.left.pane.rebuild(true)
	m.sftp.right.pane.rebuild(true)
	foundHidden := false
	for _, info := range m.sftp.left.pane.visible {
		if info.Name == ".hidden" {
			foundHidden = true
		}
	}
	if !foundHidden {
		t.Error("showHidden should include dotfiles")
	}
}

func TestPaneFilterAndSelection(t *testing.T) {
	m := testSFTPModel(t)
	p := &m.sftp.left.pane
	p.filter = "local"
	p.rebuild(false)
	if len(p.visible) != 1 || p.visible[0].Name != "local.prod-at" {
		t.Fatalf("filtered visible = %#v", p.visible)
	}
	p.toggleSelected()
	if p.selectedCount() != 1 {
		t.Fatalf("selected = %d", p.selectedCount())
	}
	p.filter = "nomatch"
	p.rebuild(false)
	if p.selectedCount() != 0 {
		t.Error("selection should be pruned when it leaves the visible set")
	}
}

func TestSFTPInputKeys(t *testing.T) {
	m := testSFTPModel(t)
	m = press(m, tea.Key{Code: 'l', Mod: tea.ModCtrl})
	if !m.sftp.pathInput {
		t.Fatal("ctrl+l should open path input")
	}
	m = press(m, tea.Key{Code: '/', Text: "/"})
	m = press(m, tea.Key{Code: 't', Text: "t"})
	m = press(m, tea.Key{Code: 'm', Text: "m"})
	m = press(m, tea.Key{Code: 'p', Text: "p"})
	if m.sftp.pathBuffer != "/tmp" {
		t.Fatalf("path buffer = %q", m.sftp.pathBuffer)
	}
	m = press(m, tea.Key{Code: tea.KeyEsc})
	if m.sftp.pathInput {
		t.Fatal("esc should close path input")
	}

	m = press(m, tea.Key{Code: 'n', Text: "n"})
	if !m.sftp.mkdirInput {
		t.Fatal("n should open mkdir input")
	}
	m = press(m, tea.Key{Code: 'a', Text: "a"})
	if m.sftp.mkdirBuffer != "a" {
		t.Fatalf("mkdir buffer = %q", m.sftp.mkdirBuffer)
	}
}

func TestSFTPConflictAndTransfersRender(t *testing.T) {
	m := testSFTPModel(t)
	m.sftp.showConflict = true
	m.sftp.pendingPlan = &transfer.Plan{
		Conflicts: []transfer.Conflict{{DstPath: "/tmp/existing", RelPath: "existing"}},
	}
	out := m.render()
	if !strings.Contains(out, "Destination already exists") {
		t.Errorf("missing conflict dialog:\n%s", out)
	}

	m.sftp.showConflict = false
	m.sftp.jobs = []transfer.JobInfo{
		{
			ID: "job-1", Direction: transfer.Upload, State: transfer.JobRunning,
			TotalFiles: 2, DoneFiles: 1, TotalBytes: 100, DoneBytes: 50,
			Percent: 50, SpeedBps: 10, Current: "a.prod-at",
		},
	}
	m.activeTab = tabTransfers
	out = m.render()
	if !strings.Contains(out, "Transfers") || !strings.Contains(out, "a.prod-at") {
		t.Errorf("missing transfers view:\n%s", out)
	}
}

func TestSFTPTabDoesNotAutoConnect(t *testing.T) {
	m := testModel()
	m.all = []host.Entry{
		{Alias: "dev-a", HostName: "192.0.2.10", User: "alice", Port: 22},
		{Alias: "prod", HostName: "10.0.0.5", User: "deploy", Port: 22},
	}
	m.setEntries(m.all, "")
	m.activeTab = tabHosts

	// Tab cycles to SFTP and only initializes the two host pickers.
	m = press(m, tea.Key{Code: tea.KeyTab})
	if m.activeTab != tabSFTP {
		t.Fatalf("tab = %v, want SFTP", m.activeTab)
	}
	if m.master != nil {
		t.Fatal("switching to SFTP must not create an SSH master")
	}
	if m.sftp == nil || m.sftp.left.status != sideChoosing || m.sftp.right.status != sideChoosing {
		t.Fatalf("expected two choosers: %#v", m.sftp)
	}
	out := m.render()
	for _, want := range []string{"Left: choose host", "Right: choose host", "Local filesystem", "dev-a"} {
		if !strings.Contains(out, want) {
			t.Errorf("render missing %q:\n%s", want, out)
		}
	}

	// The Hosts selection is only a highlighted suggestion, not a connection.
	if m.sftp.left.chooseCursor != 1 {
		t.Fatalf("left cursor = %d, want selected host suggestion", m.sftp.left.chooseCursor)
	}
	// Choosing Local on the left is instant and does not touch ssh.
	m = press(m, tea.Key{Code: 'g', Text: "g"})
	m = press(m, tea.Key{Code: tea.KeyEnter})
	if m.sftp.left.status != sideReady || m.sftp.left.session != nil {
		t.Fatalf("left side = %#v", m.sftp.left)
	}
	if m.sftp.right.status != sideChoosing {
		t.Fatalf("right side should still be choosing: %#v", m.sftp.right)
	}

	// Ctrl+O switches the active side; Tab keeps cycling top tabs.
	m = press(m, tea.Key{Code: 'o', Mod: tea.ModCtrl})
	if m.sftp.activePane != paneRight {
		t.Fatalf("active pane = %v, want right", m.sftp.activePane)
	}
	m = press(m, tea.Key{Code: tea.KeyTab})
	if m.activeTab != tabTransfers {
		t.Fatalf("tab = %v, want Transfers", m.activeTab)
	}
}

func TestSFTPArrowKeysSwitchSides(t *testing.T) {
	m := testSFTPModel(t)
	m.sftp.activePane = paneLeft
	m = press(m, tea.Key{Code: tea.KeyRight})
	if m.sftp.activePane != paneRight {
		t.Fatalf("right arrow active pane = %v, want right", m.sftp.activePane)
	}
	m = press(m, tea.Key{Code: tea.KeyLeft})
	if m.sftp.activePane != paneLeft {
		t.Fatalf("left arrow active pane = %v, want left", m.sftp.activePane)
	}
	m = press(m, tea.Key{Code: 'o', Mod: tea.ModCtrl})
	if m.sftp.activePane != paneRight {
		t.Fatalf("ctrl+o active pane = %v, want right", m.sftp.activePane)
	}
}

func TestSFTPEscResetsActiveSide(t *testing.T) {
	m := testSFTPModel(t)
	m.activeTab = tabSFTP
	m.sftp.activePane = paneLeft
	m = press(m, tea.Key{Code: tea.KeyEsc})
	if m.activeTab != tabSFTP {
		t.Fatalf("esc should not leave SFTP, active tab = %v", m.activeTab)
	}
	if m.sftp.left.status != sideChoosing {
		t.Fatalf("left side status = %v, want choosing", m.sftp.left.status)
	}
	if m.sftp.right.status != sideReady {
		t.Fatalf("right side should remain ready, got %v", m.sftp.right.status)
	}
}

func TestSFTPEscResetsFailedSide(t *testing.T) {
	m := testSFTPModel(t)
	m.activeTab = tabSFTP
	m.sftp.left.status = sideError
	m.sftp.left.err = "connection refused"
	m.sftp.activePane = paneLeft
	m = press(m, tea.Key{Code: tea.KeyEsc})
	if m.sftp.left.status != sideChoosing {
		t.Fatalf("failed side status = %v, want choosing", m.sftp.left.status)
	}
	if m.sftp.left.host.Alias != "" || m.sftp.left.err != "" {
		t.Fatalf("failed side was not reset: %#v", m.sftp.left)
	}
}

func TestSFTPCtrlHParentDirectory(t *testing.T) {
	m := testSFTPModel(t)
	root := m.sftp.left.pane.path
	m.activeTab = tabSFTP
	m.sftp.activePane = paneLeft
	m = press(m, tea.Key{Code: 'h', Mod: tea.ModCtrl})
	want := filepath.Dir(root)
	if m.sftp.left.pane.path != want {
		t.Fatalf("path = %q, want parent %q", m.sftp.left.pane.path, want)
	}
}
