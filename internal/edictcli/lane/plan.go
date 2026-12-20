package lane

import (
	"fmt"
	"strings"
)

// Envelope is the part of a full change request (the explain tool's
// result) the CLI shows: its plan.
type Envelope struct {
	Facts *struct {
		Plan struct {
			Summary string `json:"summary"`
			Steps   []struct {
				Index    int    `json:"index"`
				Action   string `json:"action"`
				Resource struct {
					Type string `json:"type"`
					Name string `json:"name"`
				} `json:"resource"`
				Operation string `json:"operation"`
			} `json:"steps"`
		} `json:"plan"`
	} `json:"facts"`
}

// PlanTree draws the plan's steps as a tree, or "" when there is no plan
// yet. ascii uses |- and `- instead of box-drawing branches.
func PlanTree(e Envelope, ascii bool) string {
	if e.Facts == nil || len(e.Facts.Plan.Steps) == 0 {
		return ""
	}
	mid, end := "├─ ", "└─ "
	if ascii {
		mid, end = "|- ", "`- "
	}
	var b strings.Builder
	b.WriteString("Plan\n")
	steps := PlanSteps(e)
	for i, s := range steps {
		branch := mid
		if i == len(steps)-1 {
			branch = end
		}
		fmt.Fprintf(&b, "  %s%s\n", branch, s)
	}
	return b.String()
}

// PlanSteps are the plan's steps, one line each.
func PlanSteps(e Envelope) []string {
	if e.Facts == nil {
		return nil
	}
	var out []string
	for _, s := range e.Facts.Plan.Steps {
		line := fmt.Sprintf("%d. %s %s %s", s.Index, Clean(s.Action), Clean(s.Resource.Type), Clean(s.Resource.Name))
		if s.Operation != "" {
			line += "  (" + Clean(s.Operation) + ")"
		}
		out = append(out, line)
	}
	return out
}
