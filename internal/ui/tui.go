package ui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/pipeline"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/progress"
)

type tickMsg time.Time

type tuiModel struct {
	tracker  *progress.Tracker
	done     <-chan pipeline.Result
	result   *pipeline.Result
	rateHist []float64
	width    int
}

var (
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("212"))
	barDone    = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	barTodo    = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	labelStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	valueStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("252"))
)

func tick() tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m tuiModel) Init() tea.Cmd { return tick() }

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case tea.KeyMsg:
		if msg.String() == "q" || msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
	case tickMsg:
		select {
		case r := <-m.done:
			m.result = &r
			return m, tea.Quit
		default:
		}
		s := m.tracker.Snapshot()
		m.rateHist = append(m.rateHist, s.RowsPerSec)
		if len(m.rateHist) > 600 {
			m.rateHist = m.rateHist[1:]
		}
		return m, tick()
	}
	return m, nil
}

func (m tuiModel) View() string {
	s := m.tracker.Snapshot()
	w := m.width
	if w < 40 {
		w = 80
	}
	barW := w - 10
	filled := int(s.Pct / 100 * float64(barW))
	if filled > barW {
		filled = barW
	}
	if filled < 0 {
		filled = 0
	}
	bar := barDone.Render(strings.Repeat("█", filled)) +
		barTodo.Render(strings.Repeat("░", barW-filled))
	eta := time.Duration(s.ETASec * float64(time.Second)).Round(time.Second)
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n", titleStyle.Render("consolidate — "+s.Phase))
	fmt.Fprintf(&b, " %s %5.1f%%\n\n", bar, s.Pct)
	fmt.Fprintf(&b, " %s %s   %s %s   %s %s\n",
		labelStyle.Render("rows"), valueStyle.Render(fmt.Sprintf("%d/%d", s.RowsDone, s.RowsTotal)),
		labelStyle.Render("speed"), valueStyle.Render(fmt.Sprintf("%.0f rows/s", s.RowsPerSec)),
		labelStyle.Render("eta"), valueStyle.Render(eta.String()))
	if s.ShardsTotal > 0 {
		fmt.Fprintf(&b, " %s %s\n", labelStyle.Render("shards"),
			valueStyle.Render(fmt.Sprintf("%d/%d", s.Shard, s.ShardsTotal)))
	}
	fmt.Fprintf(&b, "\n %s %s\n", labelStyle.Render("rate"), Sparkline(m.rateHist, w-8))
	fmt.Fprintf(&b, "\n %s\n", labelStyle.Render("q to quit"))
	return b.String()
}

// RunTUI drives the dashboard until the pipeline finishes or the user quits.
func RunTUI(t *progress.Tracker, done <-chan pipeline.Result) pipeline.Result {
	m := tuiModel{tracker: t, done: done}
	p := tea.NewProgram(m)
	final, err := p.Run()
	if err != nil {
		return pipeline.Result{Err: err}
	}
	if fm, ok := final.(tuiModel); ok && fm.result != nil {
		return *fm.result
	}
	// user quit early: wait for the pipeline so we don't abandon it mid-write
	return <-done
}
