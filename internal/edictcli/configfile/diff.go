package configfile

import (
	"encoding/json"
	"fmt"
	"strings"
)

// diffContext is the number of unchanged lines shown around a change.
const diffContext = 3

// UnifiedDiff returns a unified diff of old and new. The editor changes
// one contiguous region, so the diff trims the common leading and trailing
// lines and shows what is left as one hunk, without a general diff
// algorithm.
//
// Config files can hold other entries' secrets (headers, env values) next
// to the entry edict writes, and the diff is printed to a terminal that an
// agent may be reading. Every JSON string value on a printed line is
// therefore shown as "<redacted>" unless it is in keep (the values of the
// entry edict writes). Keys, punctuation, numbers and booleans are shown
// as they are.
func UnifiedDiff(path string, oldData, newData []byte, keep map[string]bool) string {
	if string(oldData) == string(newData) {
		return ""
	}
	a := splitLines(string(oldData))
	b := splitLines(string(newData))
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	start := max(pre-diffContext, 0)
	aEnd := min(len(a)-suf+diffContext, len(a))
	bEnd := min(len(b)-suf+diffContext, len(b))

	var sb strings.Builder
	oldName, newName := "a"+slashPath(path), "b"+slashPath(path)
	if len(oldData) == 0 {
		oldName = "/dev/null"
	}
	if len(newData) == 0 {
		// The file is removed.
		newName = "/dev/null"
	}
	fmt.Fprintf(&sb, "--- %s\n+++ %s\n", oldName, newName)
	fmt.Fprintf(&sb, "@@ -%s +%s @@\n", hunkRange(start, aEnd-start), hunkRange(start, bEnd-start))
	for _, l := range a[start:pre] {
		writeLine(&sb, " ", l, keep)
	}
	for _, l := range a[pre : len(a)-suf] {
		writeLine(&sb, "-", l, keep)
	}
	for _, l := range b[pre : len(b)-suf] {
		writeLine(&sb, "+", l, keep)
	}
	for _, l := range a[len(a)-suf : aEnd] {
		writeLine(&sb, " ", l, keep)
	}
	return sb.String()
}

// splitLines splits text into lines, each keeping its line ending, so a
// missing final newline is visible.
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func writeLine(sb *strings.Builder, prefix, line string, keep map[string]bool) {
	sb.WriteString(prefix)
	sb.WriteString(redactLine(strings.TrimRight(line, "\r\n"), keep))
	sb.WriteString("\n")
	if !strings.HasSuffix(line, "\n") {
		sb.WriteString("\\ No newline at end of file\n")
	}
}

// redacted replaces a JSON string value in a printed diff.
const redacted = `"<redacted>"`

// redactLine replaces every JSON string value on one line of a valid JSON
// document with redacted, unless keep holds its decoded text. A string
// followed by ':' is a key and is shown. JSON strings cannot contain a raw
// newline, so a line never starts or ends inside one.
func redactLine(line string, keep map[string]bool) string {
	var b strings.Builder
	i := 0
	for i < len(line) {
		if line[i] != '"' {
			b.WriteByte(line[i])
			i++
			continue
		}
		end := ScanString([]byte(line), i)
		lit := line[i:end]
		j := end
		for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
			j++
		}
		isKey := j < len(line) && line[j] == ':'
		var text string
		if isKey || (json.Unmarshal([]byte(lit), &text) == nil && keep[text]) {
			b.WriteString(lit)
		} else {
			b.WriteString(redacted)
		}
		i = end
	}
	return b.String()
}

// hunkRange formats a unified diff range: 1-based start, and the count
// when it is not 1. An empty range starts at the line before it.
func hunkRange(start, count int) string {
	switch count {
	case 0:
		return fmt.Sprintf("%d,0", start)
	case 1:
		return fmt.Sprintf("%d", start+1)
	default:
		return fmt.Sprintf("%d,%d", start+1, count)
	}
}

// slashPath makes path absolute-looking with forward slashes, for the
// diff header.
func slashPath(path string) string {
	p := strings.ReplaceAll(path, "\\", "/")
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}
