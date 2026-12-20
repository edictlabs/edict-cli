package tui

import (
	"image/color"
	"io"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/tree"

	"github.com/edictlabs/edict-cli/internal/edictcli/lane"
)

// Theme holds the colours for a light or a dark terminal. Colour only
// adds to the words and symbols; it never carries meaning alone.
type Theme struct {
	Border, OK, Wait, Bad, Faint color.Color
}

// NewTheme picks colours that read on the terminal's background.
func NewTheme(dark bool) Theme {
	ld := lipgloss.LightDark(dark)
	return Theme{
		Border: ld(lipgloss.Color("#5A56E0"), lipgloss.Color("#7D79F6")),
		OK:     ld(lipgloss.Color("#1A7F37"), lipgloss.Color("#3FB950")),
		Wait:   ld(lipgloss.Color("#9A6700"), lipgloss.Color("#D29922")),
		Bad:    ld(lipgloss.Color("#CF222E"), lipgloss.Color("#F85149")),
		Faint:  ld(lipgloss.Color("#6E7781"), lipgloss.Color("#8B949E")),
	}
}

// DetectTheme asks the terminal for its background. Call it only when
// both are terminals.
func DetectTheme(in, out *os.File) Theme {
	return NewTheme(lipgloss.HasDarkBackground(in, out))
}

func (t Theme) state(state string) lipgloss.Style {
	s := lipgloss.NewStyle().Bold(true)
	switch state {
	case "executed":
		return s.Foreground(t.OK)
	case "failed", "refused", "denied", "expired", "cancelled":
		return s.Foreground(t.Bad)
	}
	return s.Foreground(t.Wait)
}

// cardWidth is the widest a card's text gets before it wraps.
const cardWidth = 72

// ReceiptCard draws a receipt in a rounded box, or in a +--+ box when
// ascii is set.
func ReceiptCard(r lane.Receipt, t Theme, ascii bool) string {
	lines := lane.ReceiptLines(r)
	title := lipgloss.NewStyle().Bold(true).Render("Receipt " + lane.Short(r.Receipt.ID))
	body := []string{title, t.state(r.Receipt.Outcome).Render(lines[0])}
	for _, l := range lines[1:] {
		if strings.HasPrefix(l, "!! ") {
			l = lipgloss.NewStyle().Foreground(t.Bad).Render(l)
		}
		body = append(body, l)
	}
	border := lipgloss.RoundedBorder()
	if ascii {
		border = lipgloss.ASCIIBorder()
	}
	return lipgloss.NewStyle().Border(border).BorderForeground(t.Border).Padding(0, 1).Width(cardWidth+4).
		Render(strings.Join(body, "\n")) + "\n"
}

// PlanTree draws the plan's steps as a tree, or "" when there is none,
// with |- and `- branches when ascii is set.
func PlanTree(e lane.Envelope, t Theme, ascii bool) string {
	steps := lane.PlanSteps(e)
	if len(steps) == 0 {
		return ""
	}
	tr := tree.Root(lipgloss.NewStyle().Bold(true).Render("Plan")).
		EnumeratorStyle(lipgloss.NewStyle().Foreground(t.Faint).PaddingRight(1))
	if ascii {
		tr = tr.Enumerator(func(children tree.Children, i int) string {
			if i == children.Length()-1 {
				return "`-"
			}
			return "|-"
		})
	}
	for _, s := range steps {
		tr.Child(s)
	}
	return tr.String() + "\n"
}

// Print writes s, styled, reduced to what out can show: plain text when
// out is not a terminal or NO_COLOR is set.
func Print(out io.Writer, s string) error {
	_, err := lipgloss.Fprint(out, s)
	return err
}
