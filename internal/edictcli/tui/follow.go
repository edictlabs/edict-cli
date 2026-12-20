package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/timer"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/edictlabs/edict-cli/internal/edictcli/lane"
)

// Fetch reads the change's current status.
type Fetch func(ctx context.Context) (lane.Status, error)

type statusMsg struct {
	s   lane.Status
	err error
}

type pollMsg struct{}

var stopKey = key.NewBinding(key.WithKeys("ctrl+c", "q"), key.WithHelp("q", "stop watching (the change carries on)"))

type followModel struct {
	ctx     context.Context
	fetch   Fetch
	every   time.Duration
	theme   Theme
	status  lane.Status
	err     error
	stopped bool
	spin    spinner.Model
	bar     progress.Model
	expiry  *timer.Model
	help    help.Model
}

func newFollow(ctx context.Context, first lane.Status, fetch Fetch, every time.Duration, theme Theme) followModel {
	m := followModel{
		ctx: ctx, fetch: fetch, every: every, theme: theme, status: first,
		spin: spinner.New(spinner.WithSpinner(spinner.Dot)),
		bar:  progress.New(progress.WithWidth(40), progress.WithoutPercentage()),
		help: help.New(),
	}
	m.setExpiry()
	return m
}

// setExpiry starts the approval countdown while the change waits for
// approval, and stops it otherwise.
func (m *followModel) setExpiry() {
	if m.status.State != "awaiting_approval" || m.status.ExpiresAt == nil {
		m.expiry = nil
		return
	}
	left := time.Until(*m.status.ExpiresAt)
	if left <= 0 {
		m.expiry = nil
		return
	}
	t := timer.New(left, timer.WithInterval(time.Second))
	m.expiry = &t
}

// Phase is how far along a change is, from 0 to 1, for the progress bar:
// checking, approval (counting approvals received), approved, running,
// finished.
func Phase(s lane.Status) float64 {
	switch s.State {
	case "proposed", "verified":
		return 0.1
	case "awaiting_approval":
		p := 0.25
		if a := s.Approvals; a != nil && a.Required > 0 {
			p += 0.3 * float64(min(a.Received, a.Required)) / float64(a.Required)
		}
		return p
	case "approved":
		return 0.6
	case "executing":
		return 0.8
	}
	return 1
}

func (m followModel) poll() tea.Cmd {
	return tea.Tick(m.every, func(time.Time) tea.Msg { return pollMsg{} })
}

func (m followModel) Init() tea.Cmd {
	cmds := []tea.Cmd{m.spin.Tick, m.poll()}
	if m.expiry != nil {
		cmds = append(cmds, m.expiry.Init())
	}
	return tea.Batch(cmds...)
}

func finished(s lane.Status) bool { return lane.Terminal(s.State) || s.Pause != nil }

func (m followModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if key.Matches(msg, stopKey) {
			m.stopped = true
			return m, tea.Quit
		}
	case pollMsg:
		return m, func() tea.Msg {
			s, err := m.fetch(m.ctx)
			return statusMsg{s: s, err: err}
		}
	case statusMsg:
		if msg.err != nil {
			m.err = msg.err
			return m, tea.Quit
		}
		prev := m.status.State
		m.status = msg.s
		var cmds []tea.Cmd
		if m.status.State != prev {
			// A line per change of state stays in the scrollback.
			cmds = append(cmds, tea.Printf("  %s  %s", time.Now().Format("15:04:05"), lane.Mark(m.status.State)))
			m.setExpiry()
			if m.expiry != nil {
				cmds = append(cmds, m.expiry.Init())
			}
		}
		if finished(m.status) {
			return m, tea.Sequence(tea.Batch(cmds...), tea.Quit)
		}
		return m, tea.Batch(append(cmds, m.poll())...)
	case timer.TickMsg, timer.StartStopMsg, timer.TimeoutMsg:
		if m.expiry != nil {
			t, cmd := m.expiry.Update(msg)
			m.expiry = &t
			return m, cmd
		}
		return m, nil
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m followModel) View() tea.View {
	if m.stopped || m.err != nil || finished(m.status) {
		return tea.NewView("")
	}
	s := m.status
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s  %s\n", m.spin.View(), m.theme.state(s.State).Render(lane.Mark(s.State)), lane.Clean(s.Summary))
	b.WriteString("  " + m.bar.ViewAs(Phase(s)) + "\n")
	if a := s.Approvals; a != nil && s.State == "awaiting_approval" {
		fmt.Fprintf(&b, "  Approvals: %d of %d\n", a.Received, a.Required)
	}
	if m.expiry != nil && !m.expiry.Timedout() {
		fmt.Fprintf(&b, "  Approval window ends in %s\n", m.expiry.View())
	}
	if s.ApprovalURL != "" && s.State == "awaiting_approval" {
		fmt.Fprintf(&b, "  Approve in the web app: %s\n", lane.Clean(s.ApprovalURL))
	}
	b.WriteString("  " + lipgloss.NewStyle().Foreground(m.theme.Faint).Render(m.help.ShortHelpView([]key.Binding{stopKey})) + "\n")
	return tea.NewView(b.String())
}

// Follow shows a change live until it finishes, is paused, the person
// stops watching, or ctx ends. It returns the last status read and
// whether the person stopped.
func Follow(ctx context.Context, in io.Reader, out io.Writer, first lane.Status, fetch Fetch, every time.Duration, theme Theme) (lane.Status, bool, error) {
	if finished(first) {
		return first, false, nil
	}
	final, err := tea.NewProgram(newFollow(ctx, first, fetch, every, theme),
		tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out)).Run()
	m, ok := final.(followModel)
	if !ok {
		if err == nil {
			err = errors.New("the live view ended in an unexpected state")
		}
		return first, false, err
	}
	if err == nil {
		err = m.err
	}
	return m.status, m.stopped || ctx.Err() != nil, err
}
