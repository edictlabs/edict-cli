package tui

import (
	"errors"
	"io"
	"sync"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
)

type workDone struct{}

type spinModel struct {
	spin spinner.Model
	msg  string
	work func()
	done bool
}

func (m spinModel) Init() tea.Cmd {
	return tea.Batch(m.spin.Tick, func() tea.Msg { m.work(); return workDone{} })
}

func (m spinModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if _, ok := msg.(workDone); ok {
		m.done = true
		return m, tea.Quit
	}
	var cmd tea.Cmd
	m.spin, cmd = m.spin.Update(msg)
	return m, cmd
}

func (m spinModel) View() tea.View {
	if m.done {
		// Nothing stays behind: the result is printed next.
		return tea.NewView("")
	}
	return tea.NewView(m.spin.View() + " " + m.msg + "...")
}

// ErrInterrupted is what Spin returns when the person presses Ctrl+C.
var ErrInterrupted = tea.ErrInterrupted

// Spin shows a spinner and msg on out while work runs, then clears it.
// work runs exactly once, even when the spinner cannot be shown, and Spin
// returns once it has finished. On Ctrl+C, Spin calls cancel, which must
// make work return soon, and returns ErrInterrupted. Any other error means
// only that the spinner could not be shown; work still ran.
func Spin(out io.Writer, msg string, work, cancel func()) error {
	return spin(out, msg, work, cancel, nil)
}

// spin is Spin; started, when set, receives the program before it runs.
func spin(out io.Writer, msg string, work, cancel func(), started func(*tea.Program)) error {
	var once sync.Once
	finished := make(chan struct{})
	run := func() { once.Do(func() { defer close(finished); work() }) }
	m := spinModel{spin: spinner.New(spinner.WithSpinner(spinner.Dot)), msg: msg, work: run}
	p := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(out))
	if started != nil {
		started(p)
	}
	_, err := p.Run()
	if errors.Is(err, tea.ErrInterrupted) {
		cancel()
	}
	if err != nil {
		// Work that never started runs now; once it has, this waits.
		go run()
	}
	<-finished
	return err
}
