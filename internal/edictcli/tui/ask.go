package tui

import (
	"errors"
	"io"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

type askModel struct {
	input  textinput.Model
	prompt string
	done   bool
	idle   idle
}

func newAsk(prompt, placeholder string, wait time.Duration) askModel {
	in := textinput.New()
	in.Placeholder = placeholder
	in.SetWidth(72)
	in.Focus()
	return askModel{input: in, prompt: prompt, idle: idle{wait: wait, last: time.Now()}}
}

func (m askModel) Init() tea.Cmd { return tea.Batch(textinput.Blink, m.idle.tick()) }

func (m askModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if _, ok := msg.(idleMsg); ok {
		quit, cmd := m.idle.check()
		if quit {
			m.done = true
			return m, tea.Quit
		}
		return m, cmd
	}
	if k, ok := msg.(tea.KeyPressMsg); ok {
		m.idle.last = time.Now()
		switch k.String() {
		case "enter":
			m.done = true
			return m, tea.Quit
		case "ctrl+c", "esc":
			m.input.SetValue("")
			m.done = true
			return m, tea.Quit
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m askModel) View() tea.View {
	if m.done {
		return tea.NewView(m.prompt + " " + m.input.Value() + "\n")
	}
	return tea.NewView(m.prompt + "\n" + m.input.View() + "\n(enter to send, esc to cancel)\n")
}

// Ask reads one line of text; "" means the person cancelled. With no
// keypress for wait, it gives up with ErrNoAnswer.
func Ask(in io.Reader, out io.Writer, prompt, placeholder string, wait time.Duration) (string, error) {
	final, err := tea.NewProgram(newAsk(prompt, placeholder, wait), tea.WithInput(in), tea.WithOutput(out)).Run()
	if err != nil {
		return "", err
	}
	m, ok := final.(askModel)
	if !ok {
		return "", errors.New("the text input ended in an unexpected state")
	}
	if m.idle.timedOut {
		return "", ErrNoAnswer
	}
	return strings.TrimSpace(m.input.Value()), nil
}
