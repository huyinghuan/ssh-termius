package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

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

func TestSFTPConfigShowHiddenAndDisabledCannotBeBypassed(t *testing.T) {
	cfg := appconfig.Defaults(t.TempDir())
	cfg.SFTP.ShowHidden = true
	cfg.SFTP.Enabled = false
	m := New(cfg, sshconfigLoaderForTest(), nil, false)
	m.loading = false
	m.all = []host.Entry{{Alias: "prod", HostName: "10.0.0.1", User: "root", Port: 22}}
	m.setEntries(m.all, "")

	// Opening SFTP sets notice and inherits ShowHidden from config.
	m = press(m, tea.Key{Code: '2', Text: "2"})
	if m.sftp == nil || !m.sftp.showHidden {
		t.Fatalf("sftp.showHidden = %v, want true from config", m.sftp)
	}
	if m.sftp.notice == "" {
		t.Fatal("expected disabled notice")
	}
	// Pressing Enter on disabled SFTP must NOT select/connect a side.
	m = press(m, tea.Key{Code: tea.KeyEnter})
	if m.sftp.left.status != sideChoosing {
		t.Fatalf("disabled SFTP allowed side selection: status=%v", m.sftp.left.status)
	}
	// Switching from Transfers via '2' must also enforce Enabled=false.
	m = press(m, tea.Key{Code: '3', Text: "3"})
	m = press(m, tea.Key{Code: '2', Text: "2"})
	if m.sftp.notice == "" || m.sftp.initialized {
		t.Fatalf("Transfers -> 2 bypassed sftp.enabled=false: %#v", m.sftp)
	}
}

func TestSFTPDualPaneDividerAlignmentAndSelectionFeedback(t *testing.T) {
	m := testSFTPModel(t)
	m.width = 100
	m.height = 24
	// Left pane empty directory, right pane has an entry.
	m.sftp.left.pane.all = nil
	m.sftp.left.pane.rebuild(false)

	out := m.render()
	// Every body line in dual-pane SFTP must align the vertical divider at leftW.
	lines := strings.Split(out, "\n")
	leftW := (m.width - 1) / 2
	for y := 3; y < len(lines)-2; y++ {
		idx := strings.Index(lines[y], "│")
		if idx < 0 {
			t.Fatalf("line %d missing divider: %q", y, lines[y])
		}
		prefixW := lipgloss.Width(lines[y][:idx])
		if prefixW != leftW {
			t.Errorf("line %d divider column = %d, want %d: %q", y, prefixW, leftW, lines[y])
		}
	}

	// Cursor + selected must show distinct marker "▸✓" and Ctrl+A toggles off.
	m.sftp.activePane = paneRight
	m = press(m, tea.Key{Code: ' ', Text: " "})
	out = m.render()
	if !strings.Contains(out, "▸✓") {
		t.Errorf("selected cursor row missing ▸✓ marker:\n%s", out)
	}
	m = press(m, tea.Key{Code: 'a', Mod: tea.ModCtrl})
	if m.sftp.right.pane.selectedCount() != 0 {
		t.Errorf("Ctrl+A when all selected should deselect all, got %d", m.sftp.right.pane.selectedCount())
	}
}

func TestSFTPStaleMessagesDroppedAndModalBlocksTab(t *testing.T) {
	m := testSFTPModel(t)
	m.sftp.left.status = sideConnecting
	m.sftp.left.connectGen = 5
	// Stale failure from generation 4 must be ignored.
	updated, _ := m.Update(sideFailMsg{side: paneLeft, gen: 4, err: fmt.Errorf("old failure")})
	m = updated.(Model)
	if m.sftp.left.status != sideConnecting {
		t.Fatalf("stale sideFailMsg altered status to %v", m.sftp.left.status)
	}

	// Stale transferPlanMsg after session reset must be ignored.
	m.sftp.scanning = true
	m.sftp.scanGen = 3
	updated, _ = m.Update(transferPlanMsg{gen: 2, plan: &transfer.Plan{}})
	m = updated.(Model)
	if !m.sftp.scanning || m.sftp.pendingPlan != nil {
		t.Fatalf("stale transferPlanMsg was applied")
	}

	// Tab must not leave SFTP when pathInput modal is open.
	m.sftp.left.status = sideReady
	m.sftp.pathInput = true
	m = press(m, tea.Key{Code: tea.KeyTab})
	if m.activeTab != tabSFTP || !m.sftp.pathInput {
		t.Fatalf("Tab escaped pathInput modal: tab=%v pathInput=%v", m.activeTab, m.sftp.pathInput)
	}
}

func TestSFTPResolvePathAndMkdirPaneTarget(t *testing.T) {
	m := testSFTPModel(t)
	root := m.sftp.left.pane.path
	subDir := filepath.Join(root, "nested")
	if err := os.Mkdir(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Relative path resolves relative to the active pane directory, not process cwd.
	cmd := m.beginResolvePath(paneLeft, "nested")
	msg := cmd().(pathResolvedMsg)
	if msg.err != nil || msg.path != subDir {
		t.Fatalf("relative path resolve = (%q, %v), want %q", msg.path, msg.err, subDir)
	}

	// Resolving a regular file path must fail rather than corrupting the directory pane.
	cmd = m.beginResolvePath(paneLeft, "local.prod-at")
	msg = cmd().(pathResolvedMsg)
	if msg.err == nil {
		t.Fatalf("resolving a file as directory should fail, got path=%q", msg.path)
	}

	// Mkdir targets the originating pane even if activePane switches before completion,
	// and fails when directory already exists.
	cmd = m.beginMkdir(paneLeft, "fresh")
	res := cmd().(sftpActionResultMsg)
	if res.err != nil || !res.hasPane || res.pane != paneLeft {
		t.Fatalf("mkdir result = %#v", res)
	}
	cmdDup := m.beginMkdir(paneLeft, "fresh")
	if dupRes := cmdDup().(sftpActionResultMsg); dupRes.err == nil {
		t.Fatal("mkdir on existing directory should return error")
	}
}

func TestTransfersScrollingAndBounds(t *testing.T) {
	m := testSFTPModel(t)
	m.height = 12 // transfersBodyHeight = 12 - 7 = 5 rows
	m.activeTab = tabTransfers
	m.sftp.jobs = make([]transfer.JobInfo, 10)
	for i := range m.sftp.jobs {
		m.sftp.jobs[i] = transfer.JobInfo{
			ID:      fmt.Sprintf("job-%d", i+1),
			State:   transfer.JobDone,
			Current: fmt.Sprintf("file-%02d.bin", i+1),
		}
	}
	for i := 0; i < 8; i++ {
		m = press(m, tea.Key{Code: tea.KeyDown})
	}
	if m.sftp.transferCursor != 8 || m.sftp.transferOffset == 0 {
		t.Fatalf("cursor=%d offset=%d", m.sftp.transferCursor, m.sftp.transferOffset)
	}
	out := m.render()
	if !strings.Contains(out, "file-09.bin") {
		t.Errorf("scrolled transfers view missing selected job:\n%s", out)
	}
	m = press(m, tea.Key{Code: tea.KeyEnd})
	m = press(m, tea.Key{Code: tea.KeyDown})
	if m.sftp.transferCursor != 9 || m.sftp.transferOffset != 5 {
		t.Fatalf("end: cursor=%d offset=%d", m.sftp.transferCursor, m.sftp.transferOffset)
	}
	m = press(m, tea.Key{Code: tea.KeyHome})
	m = press(m, tea.Key{Code: tea.KeyUp})
	if m.sftp.transferCursor != 0 || m.sftp.transferOffset != 0 {
		t.Fatalf("home: cursor=%d offset=%d", m.sftp.transferCursor, m.sftp.transferOffset)
	}
}

func TestSFTPCopyAfterEmptySelection(t *testing.T) {
	m := testSFTPModel(t)
	p := m.sftp.active()
	p.filter = "nomatches"
	p.rebuild(false)
	next, cmd := m.Update(tea.KeyPressMsg(tea.Key{Code: 'c', Text: "c"}))
	if cmd != nil {
		next, _ = next.Update(cmd())
	}
	m = next.(Model)
	if m.sftp.scanning || m.toast != "no file selected" {
		t.Fatalf("empty selection: %q, scanning=%v", m.toast, m.sftp.scanning)
	}
	p.filter = ""
	p.rebuild(false)
	next, cmd = next.Update(tea.KeyPressMsg(tea.Key{Code: 'c', Text: "c"}))
	if cmd == nil {
		t.Errorf("retry rejected: %q, %d visible files", next.(Model).toast, len(p.visible))
	}
}

func TestSFTPKeyboardAfterResize(t *testing.T) {
	m := testSFTPModel(t)
	p := m.sftp.active()
	p.all = nil
	for i := 0; i < 10; i++ {
		p.all = append(p.all, vfs.FileInfo{Name: fmt.Sprintf("item-%02d", i), Path: fmt.Sprintf("/item-%02d", i)})
	}
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 12})
	m = next.(Model)
	p.rebuild(false)
	m = press(m, tea.Key{Code: tea.KeyEnd})
	next, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 18})
	m = next.(Model)
	if p.offset != 0 || p.cursor != 9 {
		t.Fatalf("after resize: offset=%d cursor=%d", p.offset, p.cursor)
	}
	m = press(m, tea.Key{Code: tea.KeyHome})
	m = press(m, tea.Key{Code: tea.KeyDown})
	if got := m.sftp.active().current().Name; got != "item-01" {
		t.Fatalf("selected %q", got)
	}
}

func TestSFTPAskPreservesFileCreatedAfterScan(t *testing.T) {
	m := testSFTPModel(t)
	defer m.Close()
	scan := m.beginTransferPlan()
	msg := scan().(transferPlanMsg)
	if msg.err != nil || len(msg.plan.Conflicts) != 0 || len(msg.plan.Entries) != 1 {
		t.Fatalf("expected one file with no conflicts: %#v", msg)
	}
	target := msg.plan.Entries[0].DstPath
	if err := os.WriteFile(target, []byte("new arrival"), 0o600); err != nil {
		t.Fatal(err)
	}
	next, _ := m.Update(msg)
	m = next.(Model)
	deadline := time.Now().Add(2 * time.Second)
	for m.sftp.activeTransfers() > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	m.sftp.updateJobs()
	if len(m.sftp.jobs) != 1 || m.sftp.jobs[0].State != transfer.JobFailed {
		t.Fatalf("expected unconfirmed overwrite to fail: %#v", m.sftp.jobs)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "new arrival" {
		t.Errorf("new file changed: %q, err=%v", data, err)
	}
}
