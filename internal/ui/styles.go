package ui

import "charm.land/lipgloss/v2"

var (
	colorAccent = lipgloss.Color("111")
	colorMuted  = lipgloss.Color("245")
	colorDim    = lipgloss.Color("240")
	colorText   = lipgloss.Color("252")
	colorDanger = lipgloss.Color("203")
	colorWarn   = lipgloss.Color("214")
	colorGreen  = lipgloss.Color("114")

	brandStyle = lipgloss.NewStyle().Foreground(colorAccent).Bold(true)
	tabStyle   = lipgloss.NewStyle().
			Foreground(colorMuted).
			Padding(0, 1)
	activeTabStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("232")).
			Background(colorAccent).
			Bold(true).
			Padding(0, 1)
	statusStyle   = lipgloss.NewStyle().Foreground(colorMuted)
	searchStyle   = lipgloss.NewStyle().Foreground(colorText)
	promptStyle   = lipgloss.NewStyle().Foreground(colorAccent).Bold(true)
	rowStyle      = lipgloss.NewStyle().Foreground(colorText)
	selectedStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("255")).
			Background(lipgloss.Color("237"))
	hiddenStyle = lipgloss.NewStyle().Foreground(colorDim).Faint(true)
	badgeStyle  = lipgloss.NewStyle().Foreground(colorWarn)
	proxyStyle  = lipgloss.NewStyle().Foreground(colorGreen)
	errorStyle  = lipgloss.NewStyle().Foreground(colorDanger)
	warnStyle   = lipgloss.NewStyle().Foreground(colorWarn)
	toastStyle  = lipgloss.NewStyle().Foreground(colorGreen)
	footerStyle = lipgloss.NewStyle().Foreground(colorMuted)
)

var (
	paneHeaderStyle = lipgloss.NewStyle().
			Foreground(colorMuted).
			Background(lipgloss.Color("236"))
	paneHeaderActiveStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("232")).
				Background(colorAccent).
				Bold(true)
	paneSelectedStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("255")).
				Background(lipgloss.Color("238"))
	paneMarkedStyle = lipgloss.NewStyle().
			Foreground(colorGreen).
			Bold(true)
	paneCursorMarkedStyle = lipgloss.NewStyle().
				Foreground(colorGreen).
				Background(lipgloss.Color("238")).
				Bold(true)
	dialogTitleStyle  = lipgloss.NewStyle().Foreground(colorWarn).Bold(true)
	progressDoneStyle = lipgloss.NewStyle().Foreground(colorGreen)
	progressTodoStyle = lipgloss.NewStyle().Foreground(colorDim)
)
