package ui

import (
	"path/filepath"
	"strings"

	"sshtui/internal/host"
)

type hostLine struct {
	group string
	cards []int
	part  int
}

type hostCardPos struct {
	index int
	x     int
	y     int
	width int
}

type hostLayout struct {
	lines      []hostLine
	cards      []hostCardPos
	order      []int
	totalLines int
}

type hostGroup struct {
	name    string
	indices []int
}

func (m Model) buildHostLayout() hostLayout {
	cols := m.hostCardsPerRow()
	if cols < 1 {
		cols = 1
	}
	cardW := m.hostCardWidth()

	var groups []hostGroup
	groupIndex := make(map[string]int)
	for i, e := range m.visible {
		name := hostGroupName(e)
		idx, ok := groupIndex[name]
		if !ok {
			groupIndex[name] = len(groups)
			groups = append(groups, hostGroup{name: name})
			idx = len(groups) - 1
		}
		groups[idx].indices = append(groups[idx].indices, i)
	}

	layout := hostLayout{
		cards: make([]hostCardPos, len(m.visible)),
		order: make([]int, 0, len(m.visible)),
	}
	line := 0
	for _, group := range groups {
		layout.lines = append(layout.lines, hostLine{group: group.name, part: -1})
		line++
		layout.order = append(layout.order, group.indices...)

		for rowStart := 0; rowStart < len(group.indices); rowStart += cols {
			rowTop := line
			end := min(len(group.indices), rowStart+cols)
			rowIndices := group.indices[rowStart:end]
			for part := 0; part < hostCardHeight; part++ {
				layout.lines = append(layout.lines, hostLine{cards: rowIndices, part: part})
				line++
			}
			for col, index := range rowIndices {
				layout.cards[index] = hostCardPos{
					index: index,
					x:     col * (cardW + 1),
					y:     rowTop,
					width: cardW,
				}
			}
		}
	}
	layout.totalLines = line
	return layout
}

func hostGroupName(e host.Entry) string {
	if e.SourceFile == "" {
		return "config"
	}
	name := filepath.Base(e.SourceFile)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == string(filepath.Separator) {
		return "config"
	}
	return name
}
