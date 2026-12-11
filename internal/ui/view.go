package ui

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"sshtui/internal/host"
)

const listTop = 3

type tabHit struct {
	tab    tabKind
	x0, x1 int
}

func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.WindowTitle = "sshtui"
	if m.mouse {
		v.MouseMode = tea.MouseModeCellMotion
	} else {
		v.MouseMode = tea.MouseModeNone
	}
	return v
}

func (m Model) render() string {
	width := max(20, m.width)
	height := max(8, m.height)

	lines := make([]string, 0, height)
	lines = append(lines, m.renderTabBar(width))
	lines = append(lines, lipgloss.NewStyle().Foreground(colorDim).
		Render(strings.Repeat("─", width)))
	lines = append(lines, m.renderContextLine(width))

	body := m.renderBody(width, height-5)
	if m.quitConfirm {
		body = m.renderQuitDialog(width, height-5)
	}
	for i := 0; i < height-5; i++ {
		if i < len(body) {
			lines = append(lines, body[i])
		} else {
			lines = append(lines, "")
		}
	}

	footer := m.renderFooter(width)
	lines = append(lines, footer[0], footer[1])
	return strings.Join(lines, "\n")
}

func (m Model) renderTabBar(width int) string {
	var b strings.Builder
	b.WriteString(brandStyle.Render(" sshtui "))
	b.WriteString(" ")

	for i, title := range m.tabTitles() {
		style := tabStyle
		if tabKind(i) == m.activeTab {
			style = activeTabStyle
		}
		if i > 0 {
			b.WriteString(" ")
		}
		b.WriteString(style.Render(title))
	}

	left := b.String()
	right := m.topStatus()
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return fit(left, width)
	}
	return left + strings.Repeat(" ", gap) + statusStyle.Render(right)
}

func (m Model) tabRects() []tabHit {
	x := lipgloss.Width(" sshtui ") + 1
	var hits []tabHit
	for i, title := range m.tabTitles() {
		w := lipgloss.Width(title) + 2
		hits = append(hits, tabHit{
			tab: tabKind(i),
			x0:  x,
			x1:  x + w - 1,
		})
		x += w + 1
	}
	return hits
}

func (m Model) topStatus() string {
	counts := m.counts()
	if m.loading {
		return "loading..."
	}
	switch m.activeTab {
	case tabHosts:
		supported := counts.Total - counts.Unsupported
		status := fmt.Sprintf("%d hosts", supported)
		if len(m.warnings) > 0 {
			status += fmt.Sprintf(" · !%d", len(m.warnings))
		}
		return status
	case tabSFTP:
		if s := m.sftp; s != nil {
			if s.notice != "" {
				return "error"
			}
			status := "choose hosts"
			if s.left.status == sideReady && s.right.status == sideReady {
				status = shortLabel(s.left.label(), 12) + " ↔ " + shortLabel(s.right.label(), 12)
			} else if s.left.status == sideReady || s.right.status == sideReady {
				status = "one side ready"
			}
			if active := s.activeTransfers(); active > 0 {
				status += fmt.Sprintf(" · %d active", active)
			}
			return status
		}
		return "choose hosts"
	case tabTransfers:
		if s := m.sftp; s != nil {
			return fmt.Sprintf("%d jobs · %d active", len(s.jobs), s.activeTransfers())
		}
		return "0 jobs"
	default:
		return ""
	}
}

func (m Model) renderContextLine(width int) string {
	var line string
	switch m.activeTab {
	case tabHosts:
		prefix := " Search: "
		if m.searchFocused {
			line = promptStyle.Render(prefix) + searchStyle.Render(m.query) +
				promptStyle.Render("▌")
			return fit(line, width)
		}
		if m.query != "" {
			line = promptStyle.Render(prefix) + searchStyle.Render(m.query) +
				statusStyle.Render("   esc clear")
			return fit(line, width)
		}
		line = promptStyle.Render(prefix) + statusStyle.Render("press / to filter")
	case tabSFTP:
		line = m.sftpContextLine()
	case tabTransfers:
		if s := m.sftp; s != nil {
			line = statusStyle.Render(fmt.Sprintf(" Global transfers · %d active", s.activeTransfers()))
		} else {
			line = statusStyle.Render(" Global transfer queue")
		}
	}
	return fit(line, width)
}

func (m Model) renderBody(width, height int) []string {
	if height < 1 {
		height = 1
	}
	if m.showWarnings {
		return m.renderWarnings(width, height)
	}
	if m.activeTab == tabSFTP {
		return m.renderSFTPView(width, height)
	}
	if m.activeTab == tabTransfers {
		return m.renderTransfersView(width, height)
	}
	return m.renderHosts(width, height)
}

func (m Model) renderHosts(width, height int) []string {
	lines := make([]string, 0, height)
	if m.loading && len(m.all) == 0 {
		lines = append(lines, "", fit("  "+statusStyle.Render("Reading ssh config..."), width))
		return lines
	}
	if m.loadErr != nil && len(m.all) == 0 {
		lines = append(lines, "", fit("  "+errorStyle.Render("Error: "+m.loadErr.Error()), width),
			"", fit("  "+statusStyle.Render("Press r to retry."), width))
		return lines
	}
	if len(m.visible) == 0 {
		return m.renderEmptyHosts(width, height)
	}

	layout := m.buildHostLayout()
	start := clamp(m.offset, 0, max(0, layout.totalLines-height))
	cardCache := make(map[int][hostCardHeight]string)
	for lineIdx := start; lineIdx < len(layout.lines) && len(lines) < height; lineIdx++ {
		line := layout.lines[lineIdx]
		if line.part < 0 {
			lines = append(lines, renderHostGroupHeader(line.group, width))
			continue
		}
		parts := make([]string, 0, len(line.cards))
		for _, index := range line.cards {
			card, ok := cardCache[index]
			if !ok {
				card = m.renderHostCard(m.visible[index], index == m.cursor)
				cardCache[index] = card
			}
			parts = append(parts, card[line.part])
		}
		lines = append(lines, strings.Join(parts, " "))
	}
	return lines
}

func renderHostGroupHeader(name string, width int) string {
	label := "─ " + name + " "
	if lipgloss.Width(label) >= width {
		return fit(label, width)
	}
	return statusStyle.Render(label + strings.Repeat("─", width-lipgloss.Width(label)))
}

func (m Model) renderEmptyHosts(width, height int) []string {
	counts := m.counts()
	var lines []string
	lines = append(lines, "")
	if m.query != "" {
		lines = append(lines, fit("  "+statusStyle.Render("No hosts match "+fmt.Sprintf("%q", m.query)+"."), width))
		lines = append(lines, fit("  "+statusStyle.Render("Press esc to clear the filter."), width))
		return padLines(lines, height)
	}
	if counts.Unsupported > 0 && counts.Total == counts.Unsupported {
		lines = append(lines, fit("  "+warnStyle.Render("All configured hosts use ProxyCommand."), width))
		lines = append(lines, fit("  "+statusStyle.Render("ProxyCommand is not supported by this tool."), width))
		return padLines(lines, height)
	}
	if counts.GitHidden > 0 || counts.Forced > 0 {
		lines = append(lines, fit("  "+statusStyle.Render("All hosts are hidden by filters."), width))
		if counts.GitHidden > 0 {
			lines = append(lines, fit("  "+statusStyle.Render("Press a to show git-like hosts."), width))
		}
		return padLines(lines, height)
	}
	lines = append(lines, fit("  "+statusStyle.Render("No hosts found in the ssh config."), width))
	lines = append(lines, fit("  "+statusStyle.Render("Use --ssh-config to point at another file."), width))
	return padLines(lines, height)
}

func (m Model) badges(e host.Entry) string {
	var parts []string
	if e.ProxyJump != "" {
		parts = append(parts, proxyStyle.Render("[jump]"))
	}
	switch e.HiddenBy {
	case host.HiddenGitProvider, host.HiddenGitUser:
		parts = append(parts, badgeStyle.Render("[git]"))
	case host.HiddenForced:
		parts = append(parts, badgeStyle.Render("[hidden]"))
	}
	return strings.Join(parts, " ")
}

func (m Model) renderWarnings(width, height int) []string {
	lines := make([]string, 0, height)
	rows := max(1, height-1)
	start := clamp(m.warningOffset, 0, max(0, len(m.warnings)-rows))
	end := min(len(m.warnings), start+rows)
	header := fmt.Sprintf("%d warning(s)", len(m.warnings))
	if len(m.warnings) > rows {
		header += fmt.Sprintf(" (%d-%d)", start+1, end)
	}
	lines = append(lines, fit("  "+warnStyle.Render(header), width))
	for i := start; i < end; i++ {
		warning := m.warnings[i]
		file := warning.File
		if file != "" {
			file = filepath.Base(file)
		}
		prefix := "  "
		if warning.Line > 0 {
			prefix += fmt.Sprintf("%s:%d  ", file, warning.Line)
		} else if file != "" {
			prefix += file + "  "
		}
		lines = append(lines, fit(prefix+safeName(warning.Message), width))
	}
	return lines
}

func (m Model) renderFooter(width int) [2]string {
	counts := m.counts()
	first := ""
	if m.activeTab == tabSFTP {
		if s := m.sftp; s != nil {
			first = "Left: " + s.left.label() + "   Right: " + s.right.label()
		} else {
			first = "SFTP · choose hosts"
		}
	} else if m.activeTab == tabTransfers {
		if s := m.sftp; s != nil {
			first = fmt.Sprintf("%d jobs · %d active", len(s.jobs), s.activeTransfers())
		} else {
			first = "0 jobs"
		}
	} else if selected := m.selected(); selected != nil && !m.showWarnings {
		first = selected.Alias + "  " + selected.User + "@" + selected.Target()
		if selected.SourceFile != "" {
			first += "  " + filepath.Base(selected.SourceFile) + ":" + strconv.Itoa(selected.SourceLine)
		}
	} else {
		first = fmt.Sprintf("%d hosts", counts.Total-counts.Unsupported)
	}

	var second string
	switch {
	case m.quitConfirm:
		second = "y quit · n cancel"
	case m.showWarnings:
		second = "w/esc/q close warnings · ↑↓ scroll"
	case m.toast != "":
		second = m.toast
	case m.searchFocused:
		second = "type to filter  ⏎ connect  esc clear"
	case m.activeTab == tabHosts:
		hidden := m.hiddenGitCount()
		var parts []string
		if hidden > 0 {
			if m.showHidden {
				parts = append(parts, fmt.Sprintf("%d git shown (a)", hidden))
			} else {
				parts = append(parts, fmt.Sprintf("%d hidden git (a)", hidden))
			}
		}
		if counts.Unsupported > 0 {
			parts = append(parts, fmt.Sprintf("%d skipped", counts.Unsupported))
		}
		if len(m.warnings) > 0 {
			parts = append(parts, "w warnings")
		}
		parts = append(parts, "↑↓", "/ search", "⏎ connect", "q quit")
		second = strings.Join(parts, " · ")
	case m.activeTab == tabSFTP:
		second = m.sftpFooter()
	case m.activeTab == tabTransfers:
		second = "c cancel job · C cancel all · 1/3 tabs · q back"
	default:
		second = "1 Hosts  2 SFTP  3 Transfers  q back"
	}

	first = fit(first, width)
	second = fit(second, width)
	style := footerStyle
	if m.toast != "" && !m.showWarnings {
		style = toastStyle
	}
	return [2]string{
		footerStyle.Render(first),
		style.Render(second),
	}
}

func shortLabel(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	if maxLen <= 1 {
		return "…"
	}
	return string(runes[:maxLen-1]) + "…"
}

func (m Model) hiddenGitCount() int {
	count := 0
	for _, e := range m.all {
		if host.IsGitHidden(e.HiddenBy) {
			count++
		}
	}
	return count
}

func pad(s string, width int) string {
	if width <= 0 {
		return ""
	}
	s = ansi.Truncate(s, width, "…")
	gap := width - lipgloss.Width(s)
	if gap > 0 {
		s += strings.Repeat(" ", gap)
	}
	return s
}

func fit(s string, width int) string {
	if width <= 0 {
		return ""
	}
	return ansi.Truncate(s, width, "…")
}

func clamp(v, low, high int) int {
	if v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}

func (m Model) renderHostCard(e host.Entry, selected bool) [hostCardHeight]string {
	width := m.hostCardWidth()
	inner := max(4, width-2)
	top := "╭" + strings.Repeat("─", inner) + "╮"
	bottom := "╰" + strings.Repeat("─", inner) + "╯"

	alias := " " + safeName(e.Alias)
	badges := m.badges(e)
	if badges != "" {
		alias = padBetween(alias, badges, inner)
	} else {
		alias = pad(alias, inner)
	}
	detail := " " + safeName(e.Target()) + "  " + safeName(e.User)
	detail = pad(detail, inner)

	borderStyle := statusStyle
	contentStyle := rowStyle
	if selected {
		borderStyle = lipgloss.NewStyle().Foreground(colorAccent).Bold(true)
		contentStyle = selectedStyle
	} else if e.HiddenBy != "" {
		borderStyle = hiddenStyle
		contentStyle = hiddenStyle
	}

	return [hostCardHeight]string{
		borderStyle.Render(top),
		contentStyle.Render("│" + fit(alias, inner) + "│"),
		contentStyle.Render("│" + fit(detail, inner) + "│"),
		borderStyle.Render(bottom),
	}
}
