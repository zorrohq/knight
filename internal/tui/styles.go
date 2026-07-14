package tui

import (
	"github.com/charmbracelet/lipgloss"

	"github.com/prnsh/knight/internal/core"
)

// Adaptive colors keep the UI readable on both light and dark terminal
// backgrounds (spec 50: "lipgloss.AdaptiveColor throughout").
var (
	colorYellow = lipgloss.AdaptiveColor{Light: "#8a6d00", Dark: "#e2c500"}
	colorBlue   = lipgloss.AdaptiveColor{Light: "#0057b8", Dark: "#5aa9ff"}
	colorGreen  = lipgloss.AdaptiveColor{Light: "#046307", Dark: "#4fce5d"}
	colorRed    = lipgloss.AdaptiveColor{Light: "#b00020", Dark: "#ff6b6b"}
	colorGray   = lipgloss.AdaptiveColor{Light: "#666666", Dark: "#999999"}
	colorDim    = lipgloss.AdaptiveColor{Light: "#888888", Dark: "#777777"}
	colorAccent = lipgloss.AdaptiveColor{Light: "#5f00d7", Dark: "#af87ff"}
	colorFg     = lipgloss.AdaptiveColor{Light: "#1a1a1a", Dark: "#eeeeee"}
)

var (
	headerStyle   = lipgloss.NewStyle().Bold(true).Foreground(colorFg)
	tabActive     = lipgloss.NewStyle().Bold(true).Foreground(colorAccent).Underline(true)
	tabInactive   = lipgloss.NewStyle().Foreground(colorDim)
	footerStyle   = lipgloss.NewStyle().Foreground(colorDim)
	noticeStyle   = lipgloss.NewStyle().Foreground(colorRed).Bold(true)
	cardStyle     = lipgloss.NewStyle().Padding(0, 1)
	dimStyle      = lipgloss.NewStyle().Foreground(colorDim)
	confirmStyle  = lipgloss.NewStyle().Foreground(colorRed).Bold(true)
	selectedGlyph = lipgloss.NewStyle().Foreground(colorAccent).Bold(true)
)

// badgeStyle returns the color for a job status badge (spec: pending
// yellow, running blue+spinner, completed green, failed red, cancelled
// gray).
func badgeStyle(status core.JobStatus) lipgloss.Style {
	switch status {
	case core.StatusPending:
		return lipgloss.NewStyle().Foreground(colorYellow).Bold(true)
	case core.StatusRunning:
		return lipgloss.NewStyle().Foreground(colorBlue).Bold(true)
	case core.StatusCompleted:
		return lipgloss.NewStyle().Foreground(colorGreen).Bold(true)
	case core.StatusFailed:
		return lipgloss.NewStyle().Foreground(colorRed).Bold(true)
	case core.StatusCancelled:
		return lipgloss.NewStyle().Foreground(colorGray).Bold(true)
	default:
		return lipgloss.NewStyle().Foreground(colorFg)
	}
}
