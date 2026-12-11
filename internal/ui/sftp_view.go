package ui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"sshtui/internal/transfer"
	"sshtui/internal/vfs"
)

func (m Model) sftpContextLine() string {
	s := m.sftp
	if s == nil {
		return statusStyle.Render(" SFTP · choose a host for the left and right panes")
	}
	if s.notice != "" {
		return errorStyle.Render(" SFTP · " + s.notice)
	}
	if !s.initialized {
		return statusStyle.Render(" SFTP · choose a host for the left and right panes")
	}
	line := " SFTP · Left: " + s.left.label() + " · Right: " + s.right.label()
	side := s.activeSide()
	if side.status == sideReady {
		line += " · " + s.activePane.name() + ": " + side.pane.path
		if s.filterFocused {
			line += "  /" + side.pane.filter
		}
	}
	if s.scanning {
		line += "  scanning..."
	}
	if n := s.activeTransfers(); n > 0 {
		line += fmt.Sprintf("  · %d transfer(s)", n)
	}
	return statusStyle.Render(fit(line, max(10, m.width)))
}

func (m Model) sftpFooter() string {
	s := m.sftp
	if s == nil {
		return "1/q Hosts"
	}
	switch {
	case s.notice != "":
		return "1/q Hosts"
	case s.closeConfirm:
		return "Close both sides?  y confirm · n cancel"
	case s.showConflict:
		return "o overwrite · s skip · r rename · esc cancel"
	case s.pathInput:
		return "⏎ go · esc cancel · Ctrl+U clear"
	case s.mkdirInput:
		return "⏎ create · esc cancel · Ctrl+U clear"
	case s.filterFocused:
		return "type to filter · ⏎ apply · esc clear · ↑↓ move"
	}

	side := s.activeSide()
	var second string
	switch side.status {
	case sideChoosing:
		second = "↑↓ choose host · ⏎ connect · ←/→ side · q back"
	case sideConnecting, sideAuthenticating:
		second = "connecting... · ←/→ side · q back"
	case sideError:
		second = "a auth · r retry · o choose host · esc reselect · ←/→ side"
	case sideReady:
		parts := []string{"←/→ side", "⏎ open", "⌫/Ctrl+H up", "Space select"}
		if s.left.status == sideReady && s.right.status == sideReady {
			parts = append(parts, "c copy")
		} else {
			parts = append(parts, "choose other side")
		}
		parts = append(parts, "n mkdir", "/ filter", "t transfers", "esc disconnect", "q back")
		if n := s.activeTransfers(); n > 0 {
			parts = append([]string{fmt.Sprintf("%d active", n)}, parts...)
		}
		second = strings.Join(parts, " · ")
	}
	return second
}

func (m Model) renderSFTPView(width, height int) []string {
	s := m.sftp
	if s == nil {
		return statusLines(width, height,
			"SFTP is not connected.",
			"Choose a host for the left and right panes.",
		)
	}
	if s.notice != "" {
		return statusLines(width, height, "SFTP error: "+s.notice, "Press 1 to return to Hosts.")
	}
	if !s.initialized {
		return statusLines(width, height,
			"Choose a host for the left and right panes.",
			"Each side can be a remote host or the local filesystem.",
		)
	}
	if s.closeConfirm {
		return m.renderCloseDialog(width, height, s.activeTransfers())
	}
	if s.showConflict {
		return m.renderConflictDialog(width, height)
	}
	if s.pathInput || s.mkdirInput {
		return m.renderInputDialog(width, height)
	}

	if m.sftpDual(width) {
		leftW := (width - 1) / 2
		rightW := width - leftW - 1
		left := m.renderPane(paneLeft, leftW, height)
		right := m.renderPane(paneRight, rightW, height)
		lines := make([]string, 0, height)
		sep := statusStyle.Render("│")
		for i := 0; i < height; i++ {
			lines = append(lines, pad(left[i], leftW)+sep+pad(right[i], rightW))
		}
		return lines
	}
	return m.renderPane(s.activePane, width, height)
}

func (m Model) renderPane(id paneID, width, height int) []string {
	s := m.sftp
	side := s.side(id)
	p := &side.pane
	listHeight := height - 2
	if listHeight < 1 {
		listHeight = 1
	}

	header := " " + id.name() + ": "
	right := ""
	switch side.status {
	case sideChoosing:
		header += "choose host"
		right = fmt.Sprintf("%d options ", len(m.sideChoices()))
	case sideConnecting:
		header += "connecting to " + side.host.Alias
	case sideAuthenticating:
		header += "authenticating " + side.host.Alias
	case sideError:
		header += "error"
	case sideReady:
		header += side.label() + "  " + p.path
		right = fmt.Sprintf("%d items ", len(p.visible))
		if p.selectedCount() > 0 {
			right = fmt.Sprintf("%d items · %d selected ", len(p.visible), p.selectedCount())
		}
	}
	headerLine := padBetween(header, right, width)
	headerStyle := paneHeaderStyle
	if s.activePane == id {
		headerStyle = paneHeaderActiveStyle
	}
	lines := []string{headerStyle.Width(width).Render(fit(headerLine, width))}
	lines = append(lines, statusStyle.Render(strings.Repeat("─", width)))

	switch side.status {
	case sideChoosing:
		lines = append(lines, m.renderChooserRows(id, width, listHeight)...)
	case sideConnecting:
		lines = append(lines, fit("  "+statusStyle.Render("connecting..."), width))
	case sideAuthenticating:
		lines = append(lines, fit("  "+warnStyle.Render("complete authentication in the terminal"), width))
	case sideError:
		lines = append(lines, fit("  "+errorStyle.Render(fit(side.err, max(1, width-4))), width))
		lines = append(lines, fit("  "+statusStyle.Render("a auth · r retry · o choose host · esc reselect"), width))
	case sideReady:
		if p.loading {
			lines = append(lines, fit("  "+statusStyle.Render("loading..."), width))
		} else if p.err != nil {
			lines = append(lines, fit("  "+errorStyle.Render(fit(p.err.Error(), max(1, width-4))), width))
		} else if len(p.visible) == 0 {
			lines = append(lines, fit("  "+statusStyle.Render("empty directory"), width))
		} else {
			offset := effectiveOffset(p.cursor, p.offset, len(p.visible), listHeight)
			end := min(len(p.visible), offset+listHeight)
			for i := offset; i < end; i++ {
				lines = append(lines, renderFileRow(p.visible[i], p, i == p.cursor, width))
			}
		}
	}

	for len(lines) < height {
		lines = append(lines, strings.Repeat(" ", width))
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	return lines
}

func effectiveOffset(cursor, offset, total, height int) int {
	if height < 1 {
		height = 1
	}
	if total <= 0 {
		return 0
	}
	cursor = clamp(cursor, 0, total-1)
	if cursor < offset {
		offset = cursor
	}
	if cursor >= offset+height {
		offset = cursor - height + 1
	}
	maxOff := max(0, total-height)
	return clamp(offset, 0, maxOff)
}

func (m Model) renderChooserRows(id paneID, width, height int) []string {
	s := m.sftp
	side := s.side(id)
	choices := m.sideChoices()
	if len(choices) == 0 {
		return []string{fit("  "+statusStyle.Render("no hosts available"), width)}
	}
	cursor := clamp(side.chooseCursor, 0, len(choices)-1)
	offset := effectiveOffset(cursor, side.chooseOffset, len(choices), height)
	end := min(len(choices), offset+height)
	lines := make([]string, 0, end-offset)
	for i := offset; i < end; i++ {
		choice := choices[i]
		marker := "  "
		if i == cursor {
			marker = "▸ "
		}
		label := choice.Label
		meta := "this machine"
		if !choice.Local {
			meta = choice.Host.User + "@" + choice.Host.Target()
		}
		labelW := clamp(width/3, 10, 22)
		row := marker + pad(label, labelW) + " " + pad(meta, max(1, width-3-labelW))
		style := rowStyle
		if i == cursor {
			style = paneSelectedStyle
		}
		lines = append(lines, style.Width(width).Render(fit(row, width)))
	}
	return lines
}

func renderFileRow(info vfs.FileInfo, p *paneState, cursor bool, width int) string {
	marked := p.selected[info.Path]
	marker := "  "
	switch {
	case cursor && marked:
		marker = "▸✓"
	case cursor:
		marker = "▸ "
	case marked:
		marker = "✓ "
	}
	name := safeName(info.Name)
	if info.IsDir {
		name += "/"
	} else if info.IsSymlink {
		name += "@"
	}

	if width < 42 {
		row := marker + pad(name, max(1, width-2))
		return paneRowStyle(marked, cursor).Width(width).Render(fit(row, width))
	}

	sizeW := 8
	timeW := 12
	nameW := width - 2 - sizeW - 1 - timeW - 1
	if nameW < 8 {
		nameW = 8
	}
	size := humanBytes(info.Size)
	if info.IsDir {
		size = "-"
	}
	row := marker + pad(name, nameW) + " " +
		padRight(size, sizeW) + " " +
		padRight(info.ModTime.Format("01-02 15:04"), timeW)
	return paneRowStyle(marked, cursor).Width(width).Render(fit(row, width))
}

func paneRowStyle(marked, cursor bool) lipgloss.Style {
	switch {
	case cursor && marked:
		return paneCursorMarkedStyle
	case cursor:
		return paneSelectedStyle
	case marked:
		return paneMarkedStyle
	default:
		return rowStyle
	}
}

func (m Model) renderConflictDialog(width, height int) []string {
	s := m.sftp
	lines := make([]string, 0, height)
	lines = append(lines, "", "  "+dialogTitleStyle.Render("Destination already exists"))
	if s != nil && s.pendingPlan != nil && len(s.pendingPlan.Conflicts) > 0 {
		c := s.pendingPlan.Conflicts[0]
		lines = append(lines, "  "+fit(c.DstPath, width-4))
		if len(s.pendingPlan.Conflicts) > 1 {
			lines = append(lines, "  "+statusStyle.Render(fmt.Sprintf("... and %d more conflict(s)", len(s.pendingPlan.Conflicts)-1)))
		}
	}
	lines = append(lines, "",
		fit("  "+promptStyle.Render("[O]")+"verwrite   "+
			promptStyle.Render("[S]")+"kip   "+
			promptStyle.Render("[R]")+"ename", width),
		"  "+statusStyle.Render("esc cancel"),
	)
	return padLines(lines, height)
}

func (m Model) renderQuitDialog(width, height int) []string {
	lines := []string{
		"",
		"  " + dialogTitleStyle.Render("Quit sshtui?"),
	}
	if m.sftp != nil && m.sftp.busy() {
		lines = append(lines, "  "+statusStyle.Render(fit("The SFTP session(s) will be closed.", width-4)))
	}
	if m.sftp != nil && m.sftp.activeTransfers() > 0 {
		lines = append(lines, "  "+warnStyle.Render(fit(fmt.Sprintf("%d active transfer(s) will be canceled.", m.sftp.activeTransfers()), width-4)))
	}
	lines = append(lines,
		"",
		"  "+promptStyle.Render("y")+" quit   "+promptStyle.Render("n")+" cancel",
	)
	return padLines(lines, height)
}

func (m Model) renderCloseDialog(width, height, active int) []string {
	lines := []string{
		"",
		"  " + dialogTitleStyle.Render("Close SFTP session?"),
		"  " + statusStyle.Render(fit(fmt.Sprintf("%d active transfer(s) will be canceled.", active), width-4)),
		"",
		"  " + promptStyle.Render("y") + " confirm   " + promptStyle.Render("n") + " cancel",
	}
	return padLines(lines, height)
}

func (m Model) renderInputDialog(width, height int) []string {
	s := m.sftp
	lines := []string{""}
	if s.pathInput {
		lines = append(lines,
			"  "+dialogTitleStyle.Render(fit("Go to path ("+s.pathPane.name()+")", width-4)),
			"  "+statusStyle.Render(fit("current: "+s.pane(s.pathPane).path, width-4)),
			"",
			"  "+fit(promptStyle.Render("> ")+s.pathBuffer+"▌", width-4),
			"",
			"  "+statusStyle.Render("⏎ go · esc cancel · Ctrl+U clear"),
		)
	} else {
		lines = append(lines,
			"  "+dialogTitleStyle.Render(fit("New folder in "+s.active().path, width-4)),
			"",
			"  "+fit(promptStyle.Render("> ")+s.mkdirBuffer+"▌", width-4),
			"",
			"  "+statusStyle.Render("⏎ create · esc cancel · Ctrl+U clear"),
		)
	}
	return padLines(lines, height)
}

func (m Model) renderTransfersView(width, height int) []string {
	s := m.sftp
	if s == nil || len(s.jobs) == 0 {
		return statusLines(width, height,
			"No transfers.",
			"Choose both SFTP sides, then press c in one pane to copy.",
		)
	}
	lines := make([]string, 0, height)
	active := s.activeTransfers()
	rows := max(1, height-2)
	offset := effectiveOffset(s.transferCursor, s.transferOffset, len(s.jobs), rows)
	end := min(len(s.jobs), offset+rows)
	summary := fmt.Sprintf("  %d job(s) · %d active", len(s.jobs), active)
	if len(s.jobs) > rows {
		summary += fmt.Sprintf(" (%d-%d)", offset+1, end)
	}
	lines = append(lines, fit("  "+promptStyle.Render("Transfers")+statusStyle.Render(summary), width))
	lines = append(lines, fit("  "+statusStyle.Render("DIR  STATE     PROGRESS                         FILES        SPEED"), width))
	for i := offset; i < end; i++ {
		lines = append(lines, renderJobRow(s.jobs[i], i == s.transferCursor, width))
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return lines
}

func renderJobRow(job transfer.JobInfo, selected bool, width int) string {
	dir := "→"
	if job.Direction == transfer.RightToLeft || job.Direction == transfer.Download {
		dir = "←"
	}
	state := string(job.State)
	percent := int(job.Percent + 0.5)
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	barW := 18
	filled := percent * barW / 100
	bar := progressDoneStyle.Render(strings.Repeat("█", filled)) +
		progressTodoStyle.Render(strings.Repeat("░", barW-filled))
	files := fmt.Sprintf("%d/%d", job.DoneFiles, job.TotalFiles)
	if job.Failed > 0 {
		files += fmt.Sprintf(" !%d", job.Failed)
	}
	if job.Skipped > 0 {
		files += fmt.Sprintf(" s%d", job.Skipped)
	}
	speed := humanRate(job.SpeedBps)
	row := fmt.Sprintf(" %s  %-8s %s %3d%%  %-12s %-10s %s",
		dir, state, bar, percent, files, speed, job.Current)
	if eta := humanETA(job.ETA); eta != "-" {
		row += "  ETA " + eta
	}
	if len(job.Warnings) > 0 {
		row += fmt.Sprintf("  warn:%d", len(job.Warnings))
	}
	if job.Error != "" {
		row += "  " + job.Error
	}
	row = fit(row, width)
	style := rowStyle
	if selected {
		style = paneSelectedStyle
	}
	return style.Width(width).Render(row)
}

func statusLines(width, height int, lines ...string) []string {
	out := make([]string, 0, height+2)
	out = append(out, "")
	for _, line := range lines {
		out = append(out, fit("  "+statusStyle.Render(line), width))
	}
	return padLines(out, height)
}

func padLines(lines []string, height int) []string {
	for len(lines) < height {
		lines = append(lines, "")
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	return lines
}

func padBetween(left, right string, width int) string {
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 0 {
		return pad(left, width)
	}
	return left + strings.Repeat(" ", gap) + right
}

func padRight(s string, width int) string {
	s = fit(s, width)
	if gap := width - lipgloss.Width(s); gap > 0 {
		s += strings.Repeat(" ", gap)
	}
	return s
}

func safeName(name string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '?'
		}
		return r
	}, name)
}

func humanBytes(n int64) string {
	if n < 0 {
		return "-"
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func humanRate(n float64) string {
	if n <= 0 {
		return "-"
	}
	return humanBytes(int64(n)) + "/s"
}

func humanETA(d time.Duration) string {
	if d <= 0 {
		return "-"
	}
	if d < time.Minute {
		return fmt.Sprintf("%02ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%02d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}
