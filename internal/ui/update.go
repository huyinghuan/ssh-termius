package ui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = max(20, msg.Width)
		m.height = max(8, msg.Height)
		m.ensureCursorVisible()
		m.scrollWarnings(0)
		if s := m.sftp; s != nil {
			h := m.sftpPaneBodyHeight(m.height)
			s.left.pane.height = h
			s.right.pane.height = h
			s.left.pane.fixOffset()
			s.right.pane.fixOffset()
			s.left.fixChooseOffset(h)
			s.right.fixChooseOffset(h)
			s.fixTransferOffset(m.transfersBodyHeight())
		}
		return m, nil

	case hostsLoadedMsg:
		oldAlias := m.selectedAlias()
		m.loading = false
		if msg.err != nil {
			m.loadErr = msg.err
			m.toast = "load failed: " + msg.err.Error()
			return m, nil
		}
		m.loadErr = nil
		m.warnings = msg.warnings
		m.setEntries(msg.entries, oldAlias)
		m.toast = ""
		if len(m.warnings) == 0 {
			m.showWarnings = false
		}
		return m, nil

	case sshFinishedMsg:
		m.setToastFromSSH(msg)
		if !m.cfg.ReturnAfterConnect {
			return m.quit()
		}
		return m, nil

	case tea.PasteMsg:
		if m.activeTab == tabHosts && m.searchFocused {
			m.query += sanitizeQuery(msg.Content)
			m.rebuildVisible("")
			return m, nil
		}
		if m.activeTab == tabSFTP {
			return m.handleSFTPPaste(msg.Content)
		}
		return m, nil

	case tea.MouseClickMsg:
		if !m.mouse {
			return m, nil
		}
		return m.handleMouseClick(msg)

	case tea.MouseWheelMsg:
		if !m.mouse {
			return m, nil
		}
		if m.quitConfirm {
			return m, nil
		}
		if m.showWarnings {
			mouse := msg.Mouse()
			switch mouse.Button {
			case tea.MouseWheelUp:
				m.scrollWarnings(-3)
			case tea.MouseWheelDown:
				m.scrollWarnings(3)
			}
			return m, nil
		}
		if m.activeTab != tabHosts {
			return m.handleSFTPMouseWheel(msg)
		}
		mouse := msg.Mouse()
		switch mouse.Button {
		case tea.MouseWheelUp:
			m.moveVertical(-1)
		case tea.MouseWheelDown:
			m.moveVertical(1)
		}
		return m, nil

	case sideReadyMsg, sideAuthDoneMsg, sideFailMsg,
		paneLoadedMsg, pathResolvedMsg, sftpActionResultMsg, transferPlanMsg, transferTickMsg:
		return m.handleSFTPMsg(msg)

	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}

	return m, nil
}

func (m Model) handleMouseClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	mouse := msg.Mouse()
	if mouse.Button != tea.MouseLeft {
		return m, nil
	}
	if m.hasBlockingModal() {
		return m, nil
	}

	// Top tab bar is always on the first line.
	if mouse.Y == 0 {
		for _, hit := range m.tabRects() {
			if mouse.X >= hit.x0 && mouse.X <= hit.x1 {
				cmd := m.activateTab(hit.tab)
				return m, cmd
			}
		}
		return m, nil
	}

	if m.activeTab == tabSFTP {
		return m.handleSFTPMouseClick(msg)
	}
	if m.activeTab == tabTransfers {
		return m.handleTransfersMouseClick(msg)
	}

	if mouse.Y == 2 {
		m.searchFocused = true
		return m, nil
	}

	if mouse.Y < listTop || mouse.Y >= listTop+m.listHeight() {
		return m, nil
	}
	layout := m.buildHostLayout()
	for _, pos := range layout.cards {
		screenY := listTop + pos.y - m.offset
		if mouse.Y < screenY || mouse.Y >= screenY+hostCardHeight {
			continue
		}
		if mouse.X < pos.x || mouse.X >= pos.x+pos.width {
			continue
		}
		entry := m.visible[pos.index]
		now := time.Now()
		doubleClick := !m.lastClick.IsZero() &&
			now.Sub(m.lastClick) < 400*time.Millisecond &&
			m.lastClickName == entry.Alias

		m.searchFocused = false
		m.cursor = pos.index
		m.ensureCursorVisible()
		m.lastClick = now
		m.lastClickName = entry.Alias

		if m.cfg.ConnectOnSingleClick {
			m.lastClick = time.Time{}
			m.lastClickName = ""
			return m, m.connect()
		}
		if doubleClick {
			m.lastClick = time.Time{}
			m.lastClickName = ""
			return m, m.connect()
		}
		return m, nil
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if key == "ctrl+c" {
		return m.quit()
	}
	if m.quitConfirm {
		switch key {
		case "y", "enter":
			return m.quit()
		case "n", "esc":
			m.quitConfirm = false
		}
		return m, nil
	}

	if m.showWarnings {
		switch key {
		case "w", "esc", "enter", "q":
			m.showWarnings = false
		case "up", "k":
			m.scrollWarnings(-1)
		case "down", "j":
			m.scrollWarnings(1)
		case "pgup":
			m.scrollWarnings(-max(1, m.listHeight()-1))
		case "pgdown":
			m.scrollWarnings(max(1, m.listHeight()-1))
		case "home", "g":
			m.warningOffset = 0
		case "end", "G":
			m.scrollWarnings(len(m.warnings))
		case "1", "2", "3":
			m.showWarnings = false
			return m, m.activateTab(tabKind(int(key[0] - '1')))
		}
		return m, nil
	}

	if !m.hasBlockingModal() {
		if key == "tab" || key == "ctrl+tab" {
			m.nextTab(1)
			return m, m.activateTab(m.activeTab)
		}
		if key == "shift+tab" || key == "ctrl+shift+tab" {
			m.nextTab(-1)
			return m, m.activateTab(m.activeTab)
		}
	}

	if m.activeTab == tabSFTP {
		return m.handleSFTPKey(msg)
	}
	if m.activeTab == tabTransfers {
		return m.handleTransfersKey(msg)
	}

	if m.searchFocused {
		return m.handleSearchKey(msg)
	}

	switch key {
	case "1":
		m.switchTab(tabHosts)
	case "2":
		return m, m.activateTab(tabSFTP)
	case "3":
		return m, m.activateTab(tabTransfers)
	case "q":
		if m.sftp != nil && m.sftp.busy() {
			m.quitConfirm = true
			return m, nil
		}
		return m.quit()
	case "up", "k":
		m.moveVertical(-1)
	case "down", "j":
		m.moveVertical(1)
	case "left", "h":
		m.moveCursor(-1)
	case "right", "l":
		m.moveCursor(1)
	case "pgup":
		m.movePage(-1)
	case "pgdown":
		m.movePage(1)
	case "home", "g":
		m.moveHome()
	case "end", "G":
		m.moveEnd()
	case "enter":
		return m, m.connect()
	case "/":
		m.searchFocused = true
		m.toast = ""
	case "a":
		alias := m.selectedAlias()
		m.showHidden = !m.showHidden
		m.rebuildVisible(alias)
	case "r":
		m.loading = true
		m.loadErr = nil
		m.toast = "reloading..."
		return m, m.loadCmd()
	case "w":
		if len(m.warnings) > 0 {
			m.showWarnings = true
			m.warningOffset = 0
		}
	case "esc":
		if m.query != "" {
			m.query = ""
			m.rebuildVisible("")
		}
	}

	return m, nil
}

func (m Model) handleSearchKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	switch key {
	case "esc":
		m.searchFocused = false
		m.query = ""
		m.rebuildVisible("")
		return m, nil
	case "enter":
		m.searchFocused = false
		return m, m.connect()
	case "backspace":
		runes := []rune(m.query)
		if len(runes) > 0 {
			m.query = string(runes[:len(runes)-1])
			m.rebuildVisible("")
		}
		return m, nil
	case "ctrl+u":
		m.query = ""
		m.rebuildVisible("")
		return m, nil
	case "up":
		m.moveVertical(-1)
		return m, nil
	case "down":
		m.moveVertical(1)
		return m, nil
	case "left":
		m.moveCursor(-1)
		return m, nil
	case "right":
		m.moveCursor(1)
		return m, nil
	case "pgup":
		m.movePage(-1)
		return m, nil
	case "pgdown":
		m.movePage(1)
		return m, nil
	}

	text := msg.Key().Text
	if text == "" && msg.Key().Code == tea.KeySpace {
		text = " "
	}
	if text != "" {
		m.query += sanitizeQuery(text)
		m.rebuildVisible("")
	}
	return m, nil
}

func sanitizeQuery(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\r', '\n', '\t':
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}
