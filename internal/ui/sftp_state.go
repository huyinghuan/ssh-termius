package ui

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"sshtui/internal/host"
	"sshtui/internal/openssh"
	"sshtui/internal/sftpsession"
	"sshtui/internal/transfer"
	"sshtui/internal/vfs"
)

type paneID int

const (
	paneLeft paneID = iota
	paneRight

	// Compatibility aliases kept for the existing UI tests/helpers.
	paneLocal  = paneLeft
	paneRemote = paneRight
)

type sideStatus int

const (
	sideChoosing sideStatus = iota
	sideConnecting
	sideAuthenticating
	sideReady
	sideError
)

type paneState struct {
	fs      vfs.FS
	path    string
	all     []vfs.FileInfo
	visible []vfs.FileInfo

	selected map[string]bool
	cursor   int
	offset   int
	height   int
	filter   string
	loading  bool
	err      error
	gen      int
}

type sftpSide struct {
	status sideStatus
	err    string

	host    host.Entry
	session *sftpsession.Session
	pane    paneState

	chooseCursor int
	chooseOffset int
}

type sideChoice struct {
	Label string
	Local bool
	Host  host.Entry
}

type sftpState struct {
	initialized bool
	notice      string

	left  sftpSide
	right sftpSide

	activePane    paneID
	showHidden    bool
	filterFocused bool

	pathInput  bool
	pathBuffer string
	pathPane   paneID

	mkdirInput  bool
	mkdirBuffer string

	pendingPlan    *transfer.Plan
	showConflict   bool
	conflictPolicy transfer.Policy
	scanning       bool

	transfers      *transfer.Manager
	jobs           []transfer.JobInfo
	transferCursor int
	tickRunning    bool
	lastActive     int

	closeConfirm bool
}

type sideReadyMsg struct {
	side       paneID
	host       host.Entry
	session    *sftpsession.Session
	remoteHome string
	err        error
}

type sideAuthDoneMsg struct {
	side paneID
	host host.Entry
	err  error
}

type sideFailMsg struct {
	side paneID
	err  error
}

type paneLoadedMsg struct {
	pane    paneID
	gen     int
	path    string
	entries []vfs.FileInfo
	err     error
}

type pathResolvedMsg struct {
	pane paneID
	path string
	err  error
}

type sftpActionResultMsg struct {
	message string
	err     error
	reload  bool
}

type transferPlanMsg struct {
	plan *transfer.Plan
	err  error
}

type transferTickMsg struct{}

func (p paneID) name() string {
	if p == paneRight {
		return "Right"
	}
	return "Left"
}

func (p paneID) other() paneID {
	if p == paneRight {
		return paneLeft
	}
	return paneRight
}

func (s *sftpState) pane(id paneID) *paneState {
	if id == paneRight {
		return &s.right.pane
	}
	return &s.left.pane
}

func (s *sftpState) side(id paneID) *sftpSide {
	if id == paneRight {
		return &s.right
	}
	return &s.left
}

func (s *sftpState) active() *paneState {
	return s.pane(s.activePane)
}

func (s *sftpState) activeSide() *sftpSide {
	return s.side(s.activePane)
}

func (s *sftpState) activeTransfers() int {
	if s.transfers == nil {
		return 0
	}
	return s.transfers.ActiveCount()
}

func (s *sftpState) updateJobs() {
	if s.transfers != nil {
		s.jobs = s.transfers.Snapshot()
	}
	if s.transferCursor >= len(s.jobs) {
		s.transferCursor = max(0, len(s.jobs)-1)
	}
}

func (s *sftpSide) fixChooseOffset(height int) {
	if height < 1 {
		height = 1
	}
	cursor := s.chooseCursor
	if cursor < 0 {
		cursor = 0
	}
	if cursor < s.chooseOffset {
		s.chooseOffset = cursor
	}
	if cursor >= s.chooseOffset+height {
		s.chooseOffset = cursor - height + 1
	}
	if s.chooseOffset < 0 {
		s.chooseOffset = 0
	}
}

func (s *sftpSide) label() string {
	switch s.status {
	case sideChoosing:
		return "choose"
	case sideConnecting:
		return "connecting..."
	case sideAuthenticating:
		return "auth..."
	case sideReady:
		if s.pane.fs != nil && s.pane.fs.Kind() == "local" {
			return "Local"
		}
		if s.host.Alias != "" {
			return s.host.Alias
		}
		return "ready"
	case sideError:
		return "error"
	default:
		return "none"
	}
}

func (s *sftpState) title() string {
	return "SFTP"
}

func (s *sftpState) hasSession() bool {
	return s.left.session != nil || s.right.session != nil
}

func (s *sftpState) busy() bool {
	if s.hasSession() || s.activeTransfers() > 0 {
		return true
	}
	for _, side := range []*sftpSide{&s.left, &s.right} {
		if side.status == sideConnecting || side.status == sideAuthenticating {
			return true
		}
	}
	return false
}

func newPane(fs vfs.FS, path string) paneState {
	return paneState{
		fs:       fs,
		path:     path,
		selected: make(map[string]bool),
	}
}

func (p *paneState) rebuild(showHidden bool) {
	if p.selected == nil {
		p.selected = make(map[string]bool)
	}
	filter := strings.ToLower(strings.TrimSpace(p.filter))
	visible := make([]vfs.FileInfo, 0, len(p.all))
	for _, info := range p.all {
		if !showHidden && strings.HasPrefix(info.Name, ".") {
			continue
		}
		if filter != "" && !strings.Contains(strings.ToLower(info.Name), filter) {
			continue
		}
		visible = append(visible, info)
	}
	sort.SliceStable(visible, func(i, j int) bool {
		if visible[i].IsDir != visible[j].IsDir {
			return visible[i].IsDir
		}
		return strings.ToLower(visible[i].Name) < strings.ToLower(visible[j].Name)
	})
	p.visible = visible

	keep := make(map[string]bool, len(visible))
	for _, info := range visible {
		keep[info.Path] = true
	}
	for path := range p.selected {
		if !keep[path] {
			delete(p.selected, path)
		}
	}
	if p.cursor >= len(p.visible) {
		p.cursor = len(p.visible) - 1
	}
	if p.cursor < 0 {
		p.cursor = 0
	}
	p.fixOffset()
}

func (p *paneState) current() *vfs.FileInfo {
	if p.cursor < 0 || p.cursor >= len(p.visible) {
		return nil
	}
	return &p.visible[p.cursor]
}

func (p *paneState) move(delta int) {
	if len(p.visible) == 0 {
		p.cursor = 0
		p.offset = 0
		return
	}
	p.cursor += delta
	if p.cursor < 0 {
		p.cursor = 0
	}
	if p.cursor >= len(p.visible) {
		p.cursor = len(p.visible) - 1
	}
	p.fixOffset()
}

func (p *paneState) fixOffset() {
	height := p.height
	if height <= 0 {
		height = 1
	}
	if p.cursor < p.offset {
		p.offset = p.cursor
	}
	if p.cursor >= p.offset+height {
		p.offset = p.cursor - height + 1
	}
	if p.offset < 0 {
		p.offset = 0
	}
}

func (p *paneState) toggleSelected() {
	cur := p.current()
	if cur == nil {
		return
	}
	if p.selected[cur.Path] {
		delete(p.selected, cur.Path)
	} else {
		p.selected[cur.Path] = true
	}
}

func (p *paneState) selectAll() {
	for _, info := range p.visible {
		p.selected[info.Path] = true
	}
}

func (p *paneState) selectedEntries() []vfs.FileInfo {
	out := make([]vfs.FileInfo, 0, len(p.selected))
	for _, info := range p.visible {
		if p.selected[info.Path] {
			out = append(out, info)
		}
	}
	return out
}

func (p *paneState) transferSources() []vfs.FileInfo {
	if selected := p.selectedEntries(); len(selected) > 0 {
		return selected
	}
	if cur := p.current(); cur != nil {
		return []vfs.FileInfo{*cur}
	}
	return nil
}

func (p *paneState) selectedCount() int {
	return len(p.selected)
}

func (m *Model) ensureSFTPState() *sftpState {
	if m.sftp == nil {
		m.sftp = &sftpState{
			activePane: paneLeft,
			left:       sftpSide{status: sideChoosing},
			right:      sftpSide{status: sideChoosing},
		}
	}
	return m.sftp
}

func (m *Model) ensureMaster() error {
	if m.master != nil {
		return nil
	}
	master, err := openssh.NewManager(m.cfg)
	if err != nil {
		return err
	}
	m.master = master
	return nil
}

func (m *Model) initSFTPState() {
	s := m.ensureSFTPState()
	if s.initialized {
		return
	}
	s.initialized = true
	s.activePane = paneLeft
	s.left.status = sideChoosing
	s.right.status = sideChoosing
	s.left.chooseCursor = 0
	s.right.chooseCursor = 0

	choices := m.sideChoices()
	if selected := m.selected(); selected != nil {
		for i, choice := range choices {
			if !choice.Local && choice.Host.Alias == selected.Alias {
				s.left.chooseCursor = i
				break
			}
		}
	}
}

func (m *Model) startSFTPIfNeeded() tea.Cmd {
	s := m.ensureSFTPState()
	if !m.cfg.SFTP.Enabled {
		s.notice = "SFTP is disabled in config.toml"
		return nil
	}
	s.notice = ""
	m.initSFTPState()
	return nil
}

func (m Model) sideChoices() []sideChoice {
	choices := []sideChoice{{Label: "Local filesystem", Local: true}}
	for _, e := range m.all {
		if !e.Visible(m.showHidden) {
			continue
		}
		choices = append(choices, sideChoice{Label: e.Alias, Host: e})
	}
	return choices
}

func (m *Model) chooseSide(side paneID, choice sideChoice) tea.Cmd {
	s := m.sftp
	if s == nil {
		return nil
	}
	other := s.side(side.other())
	if choice.Local && other.status == sideReady && other.pane.fs != nil && other.pane.fs.Kind() == "local" {
		m.toast = "Local is already selected on the other side"
		return nil
	}
	if !choice.Local && other.status != sideChoosing && other.host.Alias == choice.Host.Alias {
		m.toast = choice.Host.Alias + " is already selected on the other side"
		return nil
	}
	st := s.side(side)
	if st.session != nil {
		_ = st.session.Close()
		st.session = nil
	}
	if m.master != nil && st.host.Alias != "" {
		_ = m.master.Close(st.host.Alias)
	}
	st.host = host.Entry{}
	st.err = ""

	if choice.Local {
		st.status = sideReady
		home, _ := os.UserHomeDir()
		path := localStartPath(m.cfg.SFTP.LocalStart, home)
		st.pane = newPane(vfs.NewLocal(), path)
		st.pane.height = m.sftpPaneBodyHeight(m.height)
		return m.beginPaneLoad(side, path)
	}

	st.status = sideConnecting
	st.host = choice.Host
	st.pane = paneState{selected: make(map[string]bool)}
	st.pane.height = m.sftpPaneBodyHeight(m.height)
	if err := m.ensureMaster(); err != nil {
		st.status = sideError
		st.err = err.Error()
		return nil
	}
	return m.openSideCmd(side, choice.Host)
}

func (m Model) openSideCmd(side paneID, entry host.Entry) tea.Cmd {
	master := m.master
	return func() tea.Msg {
		if master == nil {
			return sideFailMsg{side: side, err: fmt.Errorf("ssh master is not available")}
		}
		if err := master.EnsureFast(entry.Alias); err != nil && !master.Check(entry.Alias) {
			return sideFailMsg{side: side, err: err}
		}
		return openSideSessionMsg(master, side, entry)
	}
}

func (m Model) interactiveAuthCmd(side paneID, entry host.Entry) tea.Cmd {
	master := m.master
	if master == nil {
		return func() tea.Msg {
			return sideFailMsg{side: side, err: fmt.Errorf("ssh master is not available")}
		}
	}
	cmd := master.InteractiveCommand(entry.Alias)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return sideAuthDoneMsg{side: side, host: entry, err: err}
	})
}

func (m Model) openAfterAuthSideCmd(side paneID, entry host.Entry) tea.Cmd {
	master := m.master
	return func() tea.Msg {
		if master == nil || !master.Check(entry.Alias) {
			return sideFailMsg{side: side, err: fmt.Errorf("authentication did not establish an ssh master")}
		}
		return openSideSessionMsg(master, side, entry)
	}
}

func openSideSessionMsg(master *openssh.Manager, side paneID, entry host.Entry) tea.Msg {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	session, err := sftpsession.Open(ctx, master, entry)
	if err != nil {
		return sideReadyMsg{side: side, host: entry, err: err}
	}
	home, err := session.Client.RealPath(".")
	if err != nil {
		_ = session.Close()
		return sideReadyMsg{side: side, host: entry, err: fmt.Errorf("resolve remote home: %w", err)}
	}
	if home == "" {
		home = "/"
	}
	return sideReadyMsg{side: side, host: entry, session: session, remoteHome: home}
}

func (m *Model) beginPaneLoad(id paneID, path string) tea.Cmd {
	s := m.sftp
	if s == nil {
		return nil
	}
	p := s.pane(id)
	if p.fs == nil {
		return nil
	}
	p.gen++
	gen := p.gen
	fs := p.fs
	p.path = path
	p.loading = true
	p.err = nil
	return func() tea.Msg {
		entries, err := fs.List(context.Background(), path)
		return paneLoadedMsg{pane: id, gen: gen, path: path, entries: entries, err: err}
	}
}

func (m *Model) beginResolvePath(id paneID, raw string) tea.Cmd {
	s := m.sftp
	if s == nil {
		return nil
	}
	p := s.pane(id)
	if p.fs == nil {
		return nil
	}
	fs := p.fs
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = p.path
	}
	return func() tea.Msg {
		path, err := fs.RealPath(context.Background(), raw)
		return pathResolvedMsg{pane: id, path: path, err: err}
	}
}

func (m *Model) beginMkdir(id paneID, name string) tea.Cmd {
	s := m.sftp
	if s == nil {
		return nil
	}
	p := s.pane(id)
	if p.fs == nil {
		return nil
	}
	fs := p.fs
	parent := p.path
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, "/\\") || name == "." || name == ".." {
		return func() tea.Msg {
			return sftpActionResultMsg{err: fmt.Errorf("invalid directory name %q", name)}
		}
	}
	target := fs.Join(parent, name)
	return func() tea.Msg {
		err := fs.MkdirAll(context.Background(), target, 0o755)
		return sftpActionResultMsg{message: "created " + target, err: err, reload: true}
	}
}

func (m *Model) beginTransferPlan() tea.Cmd {
	s := m.sftp
	if s == nil {
		return nil
	}
	if s.left.status != sideReady || s.right.status != sideReady {
		return func() tea.Msg {
			return sftpActionResultMsg{err: fmt.Errorf("choose and connect both sides first")}
		}
	}
	source := s.activeSide()
	destSide := s.side(s.activePane.other())
	sourcePane := &source.pane
	destPane := &destSide.pane
	if sourcePane.fs == nil || destPane.fs == nil {
		return nil
	}
	sources := sourcePane.transferSources()
	if len(sources) == 0 {
		return func() tea.Msg {
			return sftpActionResultMsg{err: fmt.Errorf("no file selected")}
		}
	}
	paths := make([]string, 0, len(sources))
	for _, info := range sources {
		paths = append(paths, info.Path)
	}
	direction := transfer.LeftToRight
	if s.activePane == paneRight {
		direction = transfer.RightToLeft
	}
	hostName := source.label() + " -> " + destSide.label()
	srcFS := sourcePane.fs
	dstFS := destPane.fs
	dstDir := destPane.path
	return func() tea.Msg {
		plan, err := transfer.BuildPlan(context.Background(), direction, hostName, srcFS, dstFS, paths, dstDir)
		return transferPlanMsg{plan: plan, err: err}
	}
}

func (s *sftpState) policyFromConfig(cfg string) transfer.Policy {
	switch transfer.Policy(cfg) {
	case transfer.PolicyOverwrite, transfer.PolicySkip, transfer.PolicyRename, transfer.PolicyAsk:
		return transfer.Policy(cfg)
	default:
		return transfer.PolicyAsk
	}
}

func (m *Model) startTransfer(policy transfer.Policy) tea.Cmd {
	s := m.sftp
	if s == nil || s.pendingPlan == nil {
		return nil
	}
	if s.transfers == nil {
		s.transfers = transfer.NewManager(m.cfg.SFTP.TransferWorkers)
	}
	s.transfers.Start(s.pendingPlan, policy)
	s.pendingPlan = nil
	s.showConflict = false
	s.scanning = false
	m.toast = ""
	s.updateJobs()
	s.lastActive = s.activeTransfers()
	if !s.tickRunning {
		s.tickRunning = true
		return transferTickCmd()
	}
	return nil
}

func transferTickCmd() tea.Cmd {
	return tea.Tick(200*time.Millisecond, func(time.Time) tea.Msg {
		return transferTickMsg{}
	})
}

func (m *Model) closeSide(id paneID, force bool) {
	s := m.sftp
	if s == nil {
		return
	}
	side := s.side(id)
	if side.session != nil {
		_ = side.session.Close()
		side.session = nil
	}
	if m.master != nil && side.host.Alias != "" {
		_ = m.master.Close(side.host.Alias)
	}
	side.host = host.Entry{}
	side.err = ""
	side.status = sideChoosing
	side.pane = paneState{selected: make(map[string]bool)}
	side.chooseCursor = 0
}

func (m *Model) closeSFTPSession(force bool) tea.Cmd {
	s := m.sftp
	if s == nil {
		return nil
	}
	if !force && s.transfers != nil && s.transfers.ActiveCount() > 0 {
		s.closeConfirm = true
		return nil
	}
	if s.transfers != nil {
		s.transfers.Close()
		s.transfers = nil
	}
	m.closeSide(paneLeft, true)
	m.closeSide(paneRight, true)
	s.initialized = true
	s.activePane = paneLeft
	s.jobs = nil
	s.pendingPlan = nil
	s.showConflict = false
	s.closeConfirm = false
	s.scanning = false
	s.tickRunning = false
	s.lastActive = 0
	s.notice = ""
	return nil
}

func localStartPath(cfg string, home string) string {
	if cfg == "" || cfg == "cwd" {
		if cwd, err := os.Getwd(); err == nil {
			return cwd
		}
		return home
	}
	if cfg == "home" {
		return home
	}
	if cfg == "~" {
		return home
	}
	if strings.HasPrefix(cfg, "~/") {
		return home + "/" + strings.TrimPrefix(cfg, "~/")
	}
	return cfg
}
