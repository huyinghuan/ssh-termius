package ui

import (
	"strconv"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"sshtui/internal/transfer"
	"sshtui/internal/vfs"
)

func (m Model) handleSFTPMsg(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case sideReadyMsg:
		s := m.ensureSFTPState()
		side := s.side(msg.side)
		if msg.err != nil {
			if msg.session != nil {
				_ = msg.session.Close()
			}
			side.status = sideError
			side.err = msg.err.Error()
			m.toast = msg.side.name() + " SFTP failed: " + msg.err.Error()
			return m, nil
		}
		if msg.session == nil {
			side.status = sideError
			side.err = "empty SFTP session"
			return m, nil
		}
		if side.session != nil {
			_ = side.session.Close()
		}
		side.status = sideReady
		side.host = msg.host
		side.session = msg.session
		side.err = ""
		side.pane = newPane(vfs.NewRemote(msg.session.Client), msg.remoteHome)
		side.pane.height = m.sftpPaneBodyHeight(m.height)
		m.toast = "connected " + msg.side.name() + ": " + msg.host.Alias
		return m, m.beginPaneLoad(msg.side, msg.remoteHome)

	case sideAuthDoneMsg:
		s := m.ensureSFTPState()
		side := s.side(msg.side)
		if m.master == nil || !m.master.Check(msg.host.Alias) {
			side.status = sideError
			side.err = "ssh authentication failed"
			if msg.err != nil {
				side.err += ": " + msg.err.Error()
			}
			m.toast = side.err
			return m, tea.ClearScreen
		}
		side.status = sideConnecting
		side.err = ""
		return m, tea.Sequence(tea.ClearScreen, m.openAfterAuthSideCmd(msg.side, msg.host))

	case sideFailMsg:
		s := m.ensureSFTPState()
		side := s.side(msg.side)
		side.status = sideError
		side.err = msg.err.Error()
		m.toast = msg.side.name() + " SFTP failed: " + msg.err.Error()
		return m, nil

	case paneLoadedMsg:
		s := m.sftp
		if s == nil {
			return m, nil
		}
		side := s.side(msg.pane)
		if side.status != sideReady {
			return m, nil
		}
		p := s.pane(msg.pane)
		if msg.gen != p.gen {
			return m, nil
		}
		p.loading = false
		if msg.err != nil {
			p.err = msg.err
			m.toast = msg.pane.name() + ": " + msg.err.Error()
			return m, nil
		}
		p.err = nil
		p.all = msg.entries
		p.rebuild(s.showHidden)
		p.fixOffset()
		return m, nil

	case pathResolvedMsg:
		s := m.sftp
		if s == nil || s.side(msg.pane).status != sideReady {
			return m, nil
		}
		if msg.err != nil {
			m.toast = msg.err.Error()
			return m, nil
		}
		return m, m.navigatePane(msg.pane, msg.path)

	case sftpActionResultMsg:
		if msg.err != nil {
			m.toast = msg.err.Error()
			return m, nil
		}
		if msg.message != "" {
			m.toast = msg.message
		}
		if msg.reload {
			s := m.sftp
			if s != nil && s.activeSide().status == sideReady {
				return m, m.beginPaneLoad(s.activePane, s.active().path)
			}
		}
		return m, nil

	case transferPlanMsg:
		s := m.sftp
		if s == nil {
			return m, nil
		}
		s.scanning = false
		if msg.err != nil {
			m.toast = "scan failed: " + msg.err.Error()
			return m, nil
		}
		if msg.plan == nil {
			return m, nil
		}
		s.pendingPlan = msg.plan
		policy := s.policyFromConfig(m.cfg.SFTP.Conflict)
		if policy == transfer.PolicyAsk && len(msg.plan.Conflicts) > 0 {
			s.showConflict = true
			return m, nil
		}
		if policy == transfer.PolicyAsk {
			policy = transfer.PolicyOverwrite
		}
		return m, m.startTransfer(policy)

	case transferTickMsg:
		s := m.sftp
		if s == nil {
			return m, nil
		}
		previous := s.lastActive
		s.updateJobs()
		active := s.activeTransfers()
		s.lastActive = active
		if previous > 0 && active == 0 {
			s.tickRunning = false
			m.toast = "transfer finished"
			var cmds []tea.Cmd
			if s.left.status == sideReady {
				cmds = append(cmds, m.beginPaneLoad(paneLeft, s.left.pane.path))
			}
			if s.right.status == sideReady {
				cmds = append(cmds, m.beginPaneLoad(paneRight, s.right.pane.path))
			}
			return m, tea.Batch(cmds...)
		}
		if active > 0 {
			return m, transferTickCmd()
		}
		s.tickRunning = false
		return m, nil
	}
	return m, nil
}

func (m *Model) navigatePane(id paneID, path string) tea.Cmd {
	s := m.sftp
	if s == nil {
		return nil
	}
	p := s.pane(id)
	p.filter = ""
	p.selected = make(map[string]bool)
	p.cursor = 0
	p.offset = 0
	return m.beginPaneLoad(id, path)
}

func (m Model) handleSFTPKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	s := m.sftp
	if s == nil {
		m.switchTab(tabHosts)
		return m, nil
	}
	key := msg.String()
	m.toast = ""

	if s.closeConfirm {
		switch key {
		case "y", "enter":
			return m, m.closeSFTPSession(true)
		case "n", "esc":
			s.closeConfirm = false
		}
		return m, nil
	}

	if s.showConflict {
		var policy transfer.Policy
		switch key {
		case "o":
			policy = transfer.PolicyOverwrite
		case "s":
			policy = transfer.PolicySkip
		case "r":
			policy = transfer.PolicyRename
		case "esc":
			s.pendingPlan = nil
			s.showConflict = false
			return m, nil
		}
		if policy != "" {
			return m, m.startTransfer(policy)
		}
		return m, nil
	}

	if s.pathInput {
		switch key {
		case "esc":
			s.pathInput = false
		case "enter":
			path := s.pathBuffer
			s.pathInput = false
			return m, m.beginResolvePath(s.pathPane, path)
		case "backspace", "ctrl+h":
			s.pathBuffer = dropLastRune(s.pathBuffer)
		case "ctrl+u":
			s.pathBuffer = ""
		default:
			s.pathBuffer += keyText(msg)
		}
		return m, nil
	}

	if s.mkdirInput {
		switch key {
		case "esc":
			s.mkdirInput = false
		case "enter":
			name := s.mkdirBuffer
			s.mkdirInput = false
			return m, m.beginMkdir(s.activePane, name)
		case "backspace", "ctrl+h":
			s.mkdirBuffer = dropLastRune(s.mkdirBuffer)
		case "ctrl+u":
			s.mkdirBuffer = ""
		default:
			s.mkdirBuffer += keyText(msg)
		}
		return m, nil
	}

	if s.filterFocused {
		p := s.active()
		switch key {
		case "esc":
			s.filterFocused = false
			p.filter = ""
			p.rebuild(s.showHidden)
		case "enter":
			s.filterFocused = false
		case "backspace", "ctrl+h":
			p.filter = dropLastRune(p.filter)
			p.cursor = 0
			p.offset = 0
			p.rebuild(s.showHidden)
		case "ctrl+u":
			p.filter = ""
			p.cursor = 0
			p.offset = 0
			p.rebuild(s.showHidden)
		case "up":
			p.move(-1)
		case "down":
			p.move(1)
		default:
			p.filter += keyText(msg)
			p.cursor = 0
			p.offset = 0
			p.rebuild(s.showHidden)
		}
		return m, nil
	}

	switch key {
	case "1", "q":
		m.switchTab(tabHosts)
		return m, nil
	case "esc":
		side := s.activeSide()
		if side.status == sideChoosing {
			return m, nil
		}
		if side.status == sideConnecting || side.status == sideAuthenticating {
			m.toast = "wait for the connection attempt to finish"
			return m, nil
		}
		if s.scanning || s.activeTransfers() > 0 {
			m.toast = "wait for the current transfer work before disconnecting this side"
			return m, nil
		}
		m.closeSide(s.activePane, true)
		side = s.activeSide()
		side.status = sideChoosing
		side.chooseCursor = 0
		return m, nil
	case "3", "t":
		m.switchTab(tabTransfers)
		s.updateJobs()
		if s.transfers != nil && s.transfers.ActiveCount() > 0 && !s.tickRunning {
			s.tickRunning = true
			return m, transferTickCmd()
		}
		return m, nil
	case "ctrl+w":
		return m, m.closeSFTPSession(false)
	case "left":
		s.activePane = paneLeft
		return m, nil
	case "right":
		s.activePane = paneRight
		return m, nil
	case "ctrl+o":
		s.activePane = s.activePane.other()
		return m, nil
	case "w":
		if len(m.warnings) > 0 {
			m.showWarnings = true
		}
		return m, nil
	}

	side := s.activeSide()
	choices := m.sideChoices()

	if side.status == sideChoosing {
		switch key {
		case "up", "k":
			side.chooseCursor--
		case "down", "j":
			side.chooseCursor++
		case "home", "g":
			side.chooseCursor = 0
		case "end", "G":
			side.chooseCursor = len(choices) - 1
		case "pgup":
			side.chooseCursor -= 8
		case "pgdown":
			side.chooseCursor += 8
		case "enter":
			if len(choices) > 0 {
				idx := clamp(side.chooseCursor, 0, len(choices)-1)
				return m, m.chooseSide(s.activePane, choices[idx])
			}
		}
		if side.chooseCursor < 0 {
			side.chooseCursor = 0
		}
		if side.chooseCursor >= len(choices) {
			side.chooseCursor = max(0, len(choices)-1)
		}
		side.fixChooseOffset(m.sftpPaneBodyHeight(m.height))
		return m, nil
	}

	if side.status == sideConnecting || side.status == sideAuthenticating {
		return m, nil
	}

	if side.status == sideError {
		switch key {
		case "a", "enter":
			if side.host.Alias != "" {
				if m.master == nil {
					if err := m.ensureMaster(); err != nil {
						side.err = err.Error()
						return m, nil
					}
				}
				side.status = sideAuthenticating
				side.err = ""
				return m, m.interactiveAuthCmd(s.activePane, side.host)
			}
		case "r":
			if side.host.Alias != "" {
				side.status = sideConnecting
				side.err = ""
				return m, m.openSideCmd(s.activePane, side.host)
			}
			side.status = sideChoosing
			side.chooseCursor = 0
		case "o":
			m.closeSide(s.activePane, true)
			side = s.activeSide()
			side.status = sideChoosing
			side.chooseCursor = 0
		}
		return m, nil
	}

	if side.status != sideReady {
		return m, nil
	}

	p := s.active()
	switch key {
	case "up", "k":
		p.move(-1)
	case "down", "j":
		p.move(1)
	case "pgup":
		p.move(-p.height)
	case "pgdown":
		p.move(p.height)
	case "home", "g":
		p.move(-len(p.visible))
	case "end", "G":
		p.move(len(p.visible))
	case "enter":
		cur := p.current()
		if cur != nil && cur.IsDir && !cur.IsSymlink {
			return m, m.navigatePane(s.activePane, cur.Path)
		}
	case "backspace", "ctrl+h":
		parent := p.fs.Parent(p.path)
		if parent != p.path {
			return m, m.navigatePane(s.activePane, parent)
		}
	case " ", "space":
		p.toggleSelected()
	case "ctrl+a":
		p.selectAll()
	case "c":
		if s.left.status != sideReady || s.right.status != sideReady {
			m.toast = "choose and connect both sides first"
		} else {
			s.scanning = true
			m.toast = "scanning selection..."
			return m, m.beginTransferPlan()
		}
	case "n":
		s.mkdirInput = true
		s.mkdirBuffer = ""
	case "/":
		s.filterFocused = true
	case "h":
		s.showHidden = !s.showHidden
		s.left.pane.rebuild(s.showHidden)
		s.right.pane.rebuild(s.showHidden)
	case "r":
		if p.fs != nil {
			return m, m.beginPaneLoad(s.activePane, p.path)
		}
	case "ctrl+l":
		s.pathInput = true
		s.pathBuffer = ""
		s.pathPane = s.activePane
	case "o":
		if s.activeTransfers() > 0 {
			m.toast = "wait for active transfers before changing this side"
		} else {
			m.closeSide(s.activePane, true)
			side = s.activeSide()
			side.status = sideChoosing
			side.chooseCursor = 0
		}
	}
	return m, nil
}

func (m Model) handleTransfersKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	s := m.sftp
	switch key {
	case "1", "q", "esc":
		m.switchTab(tabHosts)
	case "2":
		m.switchTab(tabSFTP)
		m.initSFTPState()
	case "3":
		// Already here.
	case "w":
		if len(m.warnings) > 0 {
			m.showWarnings = true
		}
	case "up", "k":
		if s != nil && s.transferCursor > 0 {
			s.transferCursor--
		}
	case "down", "j":
		if s != nil && s.transferCursor < len(s.jobs)-1 {
			s.transferCursor++
		}
	case "c":
		if s != nil && s.transfers != nil && s.transferCursor >= 0 && s.transferCursor < len(s.jobs) {
			s.transfers.Cancel(s.jobs[s.transferCursor].ID)
			s.updateJobs()
		}
	case "C":
		if s != nil && s.transfers != nil {
			s.transfers.CancelAll()
			s.updateJobs()
		}
	}
	return m, nil
}

func (m Model) handleSFTPPaste(content string) (tea.Model, tea.Cmd) {
	s := m.sftp
	if s == nil {
		return m, nil
	}
	content = sanitizeQuery(content)
	switch {
	case s.pathInput:
		s.pathBuffer += content
	case s.mkdirInput:
		s.mkdirBuffer += content
	case s.filterFocused:
		s.active().filter += content
		s.active().cursor = 0
		s.active().offset = 0
		s.active().rebuild(s.showHidden)
	}
	return m, nil
}

func (m *Model) Close() {
	if m.sftp != nil {
		if m.sftp.transfers != nil {
			m.sftp.transfers.Close()
		}
		var wg sync.WaitGroup
		for _, side := range []*sftpSide{&m.sftp.left, &m.sftp.right} {
			if side.session == nil {
				continue
			}
			wg.Add(1)
			session := side.session
			go func() {
				defer wg.Done()
				_ = session.Close()
			}()
		}
		wg.Wait()
	}
	if m.master != nil {
		m.master.CloseAll()
	}
}

func keyText(msg tea.KeyPressMsg) string {
	key := msg.Key()
	if key.Text != "" {
		return key.Text
	}
	if key.Code == tea.KeySpace {
		return " "
	}
	return ""
}

func dropLastRune(s string) string {
	runes := []rune(s)
	if len(runes) == 0 {
		return s
	}
	return string(runes[:len(runes)-1])
}

func (m Model) sftpDual(width int) bool {
	return width >= 80
}

func (m Model) sftpPaneBodyHeight(height int) int {
	h := height - 5 // root context line + footer
	if h < 3 {
		return 1
	}
	return h - 2 // pane header + separator
}

func (m Model) sftpPaneRects() (leftRect, rightRect rect, listTop int, listHeight int) {
	width := max(20, m.width)
	height := max(8, m.height)
	bodyHeight := m.sftpPaneBodyHeight(height)
	listTop = 5
	listHeight = bodyHeight
	if m.sftpDual(width) {
		half := width / 2
		leftRect = rect{x0: 0, x1: half - 1}
		rightRect = rect{x0: half + 1, x1: width - 1}
	} else {
		leftRect = rect{x0: 0, x1: width - 1}
		rightRect = leftRect
	}
	return
}

type rect struct {
	x0, x1 int
}

func (m Model) handleSFTPMouseClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	s := m.sftp
	if s == nil || s.showConflict || s.pathInput || s.mkdirInput || s.closeConfirm || s.filterFocused {
		return m, nil
	}
	mouse := msg.Mouse()
	if mouse.Button != tea.MouseLeft {
		return m, nil
	}
	leftRect, _, listTop, listHeight := m.sftpPaneRects()
	dual := m.sftpDual(max(20, m.width))
	pane := s.activePane
	if dual {
		if mouse.X <= leftRect.x1 {
			pane = paneLeft
		} else {
			pane = paneRight
		}
	}
	if mouse.Y < listTop {
		s.activePane = pane
		return m, nil
	}
	if mouse.Y >= listTop+listHeight {
		return m, nil
	}
	s.activePane = pane
	side := s.side(pane)
	row := mouse.Y - listTop

	if side.status == sideChoosing {
		choices := m.sideChoices()
		index := side.chooseOffset + row
		if index < 0 || index >= len(choices) {
			return m, nil
		}
		side.chooseCursor = index
		name := "sftp-choice:" + strconv.Itoa(int(pane)) + ":" + choices[index].Label
		now := time.Now()
		double := !m.lastClick.IsZero() && now.Sub(m.lastClick) < 400*time.Millisecond && m.lastClickName == name
		m.lastClick = now
		m.lastClickName = name
		if double {
			m.lastClick = time.Time{}
			m.lastClickName = ""
			return m, m.chooseSide(pane, choices[index])
		}
		return m, nil
	}

	if side.status != sideReady {
		return m, nil
	}
	p := s.pane(pane)
	index := p.offset + row
	if index < 0 || index >= len(p.visible) {
		return m, nil
	}
	cur := p.visible[index]
	now := time.Now()
	name := "sftp:" + cur.Path
	doubleClick := !m.lastClick.IsZero() &&
		now.Sub(m.lastClick) < 400*time.Millisecond &&
		m.lastClickName == name
	p.cursor = index
	p.fixOffset()
	m.lastClick = now
	m.lastClickName = name
	if doubleClick && cur.IsDir && !cur.IsSymlink {
		m.lastClick = time.Time{}
		m.lastClickName = ""
		return m, m.navigatePane(pane, cur.Path)
	}
	return m, nil
}

func (m Model) handleSFTPMouseWheel(msg tea.MouseWheelMsg) (tea.Model, tea.Cmd) {
	if m.activeTab == tabTransfers {
		return m, nil
	}
	s := m.sftp
	if s == nil {
		return m, nil
	}
	mouse := msg.Mouse()
	pane := s.activePane
	if m.sftpDual(max(20, m.width)) {
		leftRect, _, _, _ := m.sftpPaneRects()
		if mouse.X <= leftRect.x1 {
			pane = paneLeft
		} else {
			pane = paneRight
		}
		s.activePane = pane
	}
	side := s.side(pane)
	if side.status == sideChoosing {
		choices := len(m.sideChoices())
		switch mouse.Button {
		case tea.MouseWheelUp:
			side.chooseCursor -= 3
		case tea.MouseWheelDown:
			side.chooseCursor += 3
		}
		side.chooseCursor = clamp(side.chooseCursor, 0, max(0, choices-1))
		side.fixChooseOffset(m.sftpPaneBodyHeight(m.height))
		return m, nil
	}
	if side.status != sideReady {
		return m, nil
	}
	p := &side.pane
	switch mouse.Button {
	case tea.MouseWheelUp:
		p.move(-3)
	case tea.MouseWheelDown:
		p.move(3)
	}
	return m, nil
}

func (m Model) handleTransfersMouseClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	s := m.sftp
	if s == nil || s.transfers == nil {
		return m, nil
	}
	mouse := msg.Mouse()
	if mouse.Button != tea.MouseLeft || mouse.Y < 5 {
		return m, nil
	}
	index := int(mouse.Y) - 5
	if index < 0 || index >= len(s.jobs) {
		return m, nil
	}
	s.transferCursor = index
	return m, nil
}
