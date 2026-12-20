// Package tui is edict's terminal interface: pickers, a spinner, a live
// view of a change, and cards. It runs inline, never in the alternate
// screen, so what it shows stays in the terminal's scrollback. It is used
// only on a terminal; everywhere else edict prints plain text.
package tui

import (
	"errors"
	"io"
	"time"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"

	"github.com/edictlabs/edict-cli/internal/edictcli/lane"
)

// Item is one choice in a picker. A choice with Disabled set is shown with
// that reason and cannot be chosen.
type Item struct {
	Title    string
	Detail   string
	Disabled string
}

type listItem struct {
	Item
	index int
}

func (i listItem) FilterValue() string { return lane.Clean(i.Item.Title + " " + i.Detail) }
func (i listItem) Title() string       { return lane.Clean(i.Item.Title) }

func (i listItem) Description() string {
	if i.Disabled != "" {
		return "unavailable: " + lane.Clean(i.Disabled)
	}
	return lane.Clean(i.Detail)
}

// maxPickerHeight keeps a picker to part of the screen, since it is
// drawn inline below the command.
const maxPickerHeight = 20

// ErrNoAnswer means nobody pressed a key before the picker or text input
// gave up.
var ErrNoAnswer = errors.New("no answer")

// idleMsg asks whether the person has been quiet for the whole wait.
type idleMsg struct{}

// idle tracks the last keypress and gives up after wait without one.
type idle struct {
	wait     time.Duration
	last     time.Time
	timedOut bool
}

func (d idle) tick() tea.Cmd {
	return tea.Tick(d.wait-time.Since(d.last), func(time.Time) tea.Msg { return idleMsg{} })
}

// check handles an idleMsg: it reports whether to give up, and otherwise
// waits for the rest of the time.
func (d *idle) check() (bool, tea.Cmd) {
	if time.Since(d.last) >= d.wait {
		d.timedOut = true
		return true, nil
	}
	return false, d.tick()
}

type pickerModel struct {
	list   list.Model
	chosen int
	done   bool
	idle   idle
}

func newPicker(title string, items []Item, wait time.Duration) pickerModel {
	rows := make([]list.Item, len(items))
	for i, it := range items {
		rows[i] = listItem{Item: it, index: i}
	}
	d := list.NewDefaultDelegate()
	height := min(len(items)*(d.Height()+d.Spacing())+6, maxPickerHeight)
	l := list.New(rows, d, 80, height)
	l.Title = lane.Clean(title)
	l.SetShowStatusBar(false)
	return pickerModel{list: l, chosen: -1, idle: idle{wait: wait, last: time.Now()}}
}

func (m pickerModel) Init() tea.Cmd { return m.idle.tick() }

func (m pickerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case idleMsg:
		quit, cmd := m.idle.check()
		if quit {
			m.done = true
			return m, tea.Quit
		}
		return m, cmd
	case tea.WindowSizeMsg:
		m.list.SetWidth(msg.Width)
	case tea.KeyPressMsg:
		m.idle.last = time.Now()
		if m.list.FilterState() == list.Filtering {
			break
		}
		switch msg.String() {
		case "enter":
			it, ok := m.list.SelectedItem().(listItem)
			if !ok {
				return m, nil
			}
			if it.Disabled != "" {
				return m, m.list.NewStatusMessage("Cannot choose this one: " + lane.Clean(it.Disabled))
			}
			m.chosen, m.done = it.index, true
			return m, tea.Quit
		case "ctrl+c", "q":
			m.done = true
			return m, tea.Quit
		case "esc":
			// The first esc clears a filter; with none, it quits.
			if m.list.FilterState() == list.Unfiltered {
				m.done = true
				return m, tea.Quit
			}
		}
	}
	var cmd tea.Cmd
	m.list, cmd = m.list.Update(msg)
	return m, cmd
}

func (m pickerModel) View() tea.View {
	if m.done {
		// What stays in the scrollback once the picker closes.
		if m.chosen < 0 {
			return tea.NewView(m.list.Title + " nothing chosen\n")
		}
		it, ok := m.list.SelectedItem().(listItem)
		if !ok {
			return tea.NewView(m.list.Title + "\n")
		}
		return tea.NewView(m.list.Title + " " + it.Title() + "\n")
	}
	return tea.NewView(m.list.View())
}

// Pick shows items in a list with filtering and a help line, and returns
// the index of the chosen one, or -1 when the person quits. With no
// keypress for wait, it gives up with ErrNoAnswer.
func Pick(in io.Reader, out io.Writer, title string, items []Item, wait time.Duration) (int, error) {
	final, err := tea.NewProgram(newPicker(title, items, wait), tea.WithInput(in), tea.WithOutput(out)).Run()
	if err != nil {
		return -1, err
	}
	m, ok := final.(pickerModel)
	if !ok {
		return -1, errors.New("the picker ended in an unexpected state")
	}
	if m.idle.timedOut {
		return -1, ErrNoAnswer
	}
	return m.chosen, nil
}
