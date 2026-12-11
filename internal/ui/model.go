package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"sshtui/internal/appconfig"
	"sshtui/internal/host"
	"sshtui/internal/launcher"
	"sshtui/internal/openssh"
	"sshtui/internal/sshconfig"
)

type tabKind int

const (
	tabHosts tabKind = iota
	tabSFTP
	tabTransfers
)

const tabCount = 3

var baseTabTitles = []string{"Hosts", "SFTP", "Transfers"}

type Model struct {
	cfg      appconfig.Config
	loader   sshconfig.Loader
	launcher *launcher.Launcher
	mouse    bool

	width  int
	height int

	activeTab tabKind

	all      []host.Entry
	visible  []host.Entry
	warnings []sshconfig.Warning
	loading  bool
	loadErr  error

	query         string
	searchFocused bool
	cursor        int
	offset        int
	showHidden    bool
	showWarnings  bool
	warningOffset int

	toast       string
	quitConfirm bool

	lastClick     time.Time
	lastClickName string

	master *openssh.Manager
	sftp   *sftpState
}

type hostsLoadedMsg struct {
	entries  []host.Entry
	warnings []sshconfig.Warning
	err      error
}

type sshFinishedMsg struct {
	alias string
	err   error
}

// New creates the root TUI model.
func New(cfg appconfig.Config, loader sshconfig.Loader, l *launcher.Launcher, showHidden bool) Model {
	return Model{
		cfg:        cfg,
		loader:     loader,
		launcher:   l,
		mouse:      cfg.Mouse,
		width:      80,
		height:     24,
		activeTab:  tabHosts,
		loading:    true,
		showHidden: showHidden,
	}
}

func (m Model) Init() tea.Cmd {
	return m.loadCmd()
}

func (m Model) loadCmd() tea.Cmd {
	return func() tea.Msg {
		result, err := m.loader.Load()
		if err != nil {
			return hostsLoadedMsg{err: err}
		}
		entries := host.Build(result.Hosts)
		entries = host.Apply(entries, rulesFromConfig(m.cfg))
		entries = host.Sort(entries, m.cfg.Sort)
		return hostsLoadedMsg{
			entries:  entries,
			warnings: result.Warnings,
		}
	}
}

func rulesFromConfig(cfg appconfig.Config) host.Rules {
	return host.Rules{
		HideGitLike: cfg.Filter.HideGitLike,
		HideUserGit: cfg.Filter.HideUserGit,
		GitDomains:  append([]string(nil), cfg.Filter.GitDomains...),
		ForceShow:   append([]string(nil), cfg.Filter.ForceShow...),
		ForceHide:   append([]string(nil), cfg.Filter.ForceHide...),
	}
}

func (m *Model) setEntries(entries []host.Entry, keepAlias string) {
	m.all = entries
	m.rebuildVisible(keepAlias)
}

func (m *Model) rebuildVisible(keepAlias string) {
	if keepAlias == "" {
		keepAlias = m.selectedAlias()
	}
	q := strings.ToLower(strings.TrimSpace(m.query))
	visible := make([]host.Entry, 0, len(m.all))
	for _, e := range m.all {
		if !e.Visible(m.showHidden) {
			continue
		}
		if q != "" && !matchesQuery(e, q) {
			continue
		}
		visible = append(visible, e)
	}
	m.visible = visible

	if keepAlias != "" {
		for i, e := range m.visible {
			if e.Alias == keepAlias {
				m.cursor = i
				m.ensureCursorVisible()
				return
			}
		}
	}
	if m.cursor >= len(m.visible) {
		m.cursor = len(m.visible) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	m.ensureCursorVisible()
}

func matchesQuery(e host.Entry, query string) bool {
	return strings.Contains(strings.ToLower(e.Alias), query) ||
		strings.Contains(strings.ToLower(e.HostName), query) ||
		strings.Contains(strings.ToLower(e.User), query)
}

func (m Model) selectedAlias() string {
	e := m.selected()
	if e == nil {
		return ""
	}
	return e.Alias
}

func (m Model) selected() *host.Entry {
	if m.cursor < 0 || m.cursor >= len(m.visible) {
		return nil
	}
	return &m.visible[m.cursor]
}

func (m Model) listHeight() int {
	h := m.height - 5
	if h < 1 {
		return 1
	}
	return h
}

func (m *Model) moveCursor(delta int) {
	layout := m.buildHostLayout()
	if len(layout.order) == 0 {
		m.cursor = 0
		m.offset = 0
		return
	}
	pos := 0
	for i, idx := range layout.order {
		if idx == m.cursor {
			pos = i
			break
		}
	}
	pos = clamp(pos+delta, 0, len(layout.order)-1)
	m.cursor = layout.order[pos]
	m.ensureCursorVisible()
}

func (m *Model) moveHome() {
	layout := m.buildHostLayout()
	if len(layout.order) == 0 {
		m.cursor = 0
		m.offset = 0
		return
	}
	m.cursor = layout.order[0]
	m.ensureCursorVisible()
}

func (m *Model) moveEnd() {
	layout := m.buildHostLayout()
	if len(layout.order) == 0 {
		m.cursor = 0
		m.offset = 0
		return
	}
	m.cursor = layout.order[len(layout.order)-1]
	m.ensureCursorVisible()
}

const hostCardHeight = 4

func (m Model) hostCardWidth() int {
	if m.width < 56 {
		return max(20, m.width)
	}
	cols := 3
	if m.width >= 140 {
		cols = 4
	}
	return clamp((m.width-(cols-1))/cols, 24, 40)
}

func (m Model) hostCardsPerRow() int {
	return max(1, (m.width+1)/(m.hostCardWidth()+1))
}

func (m *Model) ensureCursorVisible() {
	layout := m.buildHostLayout()
	if len(layout.cards) == 0 {
		m.offset = 0
		return
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(layout.cards) {
		m.cursor = len(layout.cards) - 1
	}
	height := m.listHeight()
	maxOffset := max(0, layout.totalLines-height)
	m.offset = clamp(m.offset, 0, maxOffset)
	pos := layout.cards[m.cursor]
	if pos.y < m.offset {
		m.offset = pos.y
	}
	if pos.y+hostCardHeight > m.offset+height {
		m.offset = pos.y + hostCardHeight - height
	}
	m.offset = clamp(m.offset, 0, maxOffset)
}

func (m *Model) moveVertical(delta int) {
	layout := m.buildHostLayout()
	if len(layout.cards) == 0 {
		return
	}
	if m.cursor < 0 || m.cursor >= len(layout.cards) {
		m.cursor = clamp(m.cursor, 0, len(layout.cards)-1)
	}
	cur := layout.cards[m.cursor]
	best := -1
	for i, pos := range layout.cards {
		if i == m.cursor {
			continue
		}
		if delta < 0 {
			if pos.y >= cur.y {
				continue
			}
			if best < 0 || pos.y > layout.cards[best].y ||
				(pos.y == layout.cards[best].y && abs(pos.x-cur.x) < abs(layout.cards[best].x-cur.x)) {
				best = i
			}
		} else {
			if pos.y <= cur.y {
				continue
			}
			if best < 0 || pos.y < layout.cards[best].y ||
				(pos.y == layout.cards[best].y && abs(pos.x-cur.x) < abs(layout.cards[best].x-cur.x)) {
				best = i
			}
		}
	}
	if best >= 0 {
		m.cursor = best
	}
	m.ensureCursorVisible()
}

func (m *Model) movePage(delta int) {
	layout := m.buildHostLayout()
	if len(layout.order) == 0 {
		return
	}
	height := m.listHeight()
	maxOffset := max(0, layout.totalLines-height)
	newOffset := clamp(m.offset+delta*height, 0, maxOffset)
	m.offset = newOffset

	target := -1
	if delta >= 0 {
		for _, idx := range layout.order {
			if layout.cards[idx].y >= newOffset {
				target = idx
				break
			}
		}
	} else {
		for i := len(layout.order) - 1; i >= 0; i-- {
			idx := layout.order[i]
			pos := layout.cards[idx]
			if pos.y+hostCardHeight <= newOffset+height {
				target = idx
				break
			}
		}
	}
	if target < 0 {
		target = clamp(m.cursor, 0, len(layout.cards)-1)
	}
	m.cursor = target
	m.ensureCursorVisible()
}

func (m *Model) scrollWarnings(delta int) {
	rows := max(1, m.listHeight()-1)
	maxOff := max(0, len(m.warnings)-rows)
	m.warningOffset = clamp(m.warningOffset+delta, 0, maxOff)
}

func (m Model) hasBlockingModal() bool {
	if m.quitConfirm || m.showWarnings {
		return true
	}
	if m.activeTab == tabSFTP && m.sftp != nil && m.sftp.hasModal() {
		return true
	}
	return false
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (m Model) counts() host.Counts {
	return host.Count(m.all, m.showHidden)
}

func (m *Model) switchTab(t tabKind) {
	if t < tabHosts || t > tabTransfers {
		return
	}
	m.activeTab = t
	m.searchFocused = false
	m.showWarnings = false
}

func (m *Model) nextTab(delta int) {
	next := (int(m.activeTab) + delta) % tabCount
	if next < 0 {
		next += tabCount
	}
	m.switchTab(tabKind(next))
}

func (m Model) tabTitles() []string {
	titles := append([]string(nil), baseTabTitles...)
	if s := m.sftp; s != nil {
		titles[tabSFTP] = s.title()
		if active := s.activeTransfers(); active > 0 {
			titles[tabTransfers] = fmt.Sprintf("Transfers (%d)", active)
		}
	}
	return titles
}

func (m *Model) activateTab(t tabKind) tea.Cmd {
	m.switchTab(t)
	switch t {
	case tabSFTP:
		return m.startSFTPIfNeeded()
	case tabTransfers:
		if s := m.sftp; s != nil {
			s.updateJobs()
			s.fixTransferOffset(m.transfersBodyHeight())
			if s.transfers != nil && s.transfers.ActiveCount() > 0 && !s.tickRunning {
				s.tickRunning = true
				return transferTickCmd()
			}
		}
	}
	return nil
}

func (m Model) quit() (Model, tea.Cmd) {
	return m, tea.Quit
}

func (m *Model) connect() tea.Cmd {
	e := m.selected()
	if e == nil {
		return nil
	}
	cmd, err := m.launcher.Command(e.Alias)
	if err != nil {
		m.toast = "cannot connect: " + err.Error()
		return nil
	}
	m.toast = ""
	alias := e.Alias
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return sshFinishedMsg{alias: alias, err: err}
	})
}

func (m *Model) setToastFromSSH(msg sshFinishedMsg) {
	if msg.err == nil {
		m.toast = "disconnected from " + msg.alias
		return
	}
	if code, ok := launcher.ExitCode(msg.err); ok {
		m.toast = "ssh " + msg.alias + " exited with status " + strconv.Itoa(code)
		return
	}
	m.toast = "ssh " + msg.alias + ": " + msg.err.Error()
}
