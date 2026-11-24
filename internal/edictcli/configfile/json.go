package configfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// The editor changes one member of an object, or one element of an
// array, in a client's JSON config and leaves every other byte as it was:
// other entries, other settings, key order, indentation and line endings.
// Clients rewrite these files themselves, so reformatting them would make
// every diff noise and could lose a layout the developer chose.
//
// It works on bytes that json.Valid accepted, so the scanner below can
// assume well-formed input. Callers check every edit by decoding the
// result.

// Member is one key/value pair of an object, as byte offsets.
type Member struct {
	Key      string
	KeyStart int // offset of the key's opening quote
	ValStart int
	ValEnd   int // offset just past the value
}

// Object is a JSON object's span and members.
type Object struct {
	Open, Close int // offsets of '{' and '}'
	Members     []Member
}

// Element is one value of an array, as byte offsets.
type Element struct {
	Start, End int
}

// Array is a JSON array's span and elements.
type Array struct {
	Open, Close int // offsets of '[' and ']'
	Elements    []Element
}

// ErrNotJSON means the file is not plain JSON. Some clients allow
// comments and trailing commas (JSONC); the editor refuses those files
// rather than guess.
var ErrNotJSON = errors.New("the file is not plain JSON (it may contain comments or trailing commas)")

func skipWS(data []byte, i int) int {
	for i < len(data) {
		switch data[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// ScanString returns the offset just past the string starting at i. On a
// string that is not terminated it returns len(data), never more.
func ScanString(data []byte, i int) int {
	i++ // opening quote
	for i < len(data) {
		switch data[i] {
		case '\\':
			i += 2
		case '"':
			return i + 1
		default:
			i++
		}
	}
	return min(i, len(data))
}

// scanValue returns the offset just past the value starting at i.
func scanValue(data []byte, i int) int {
	switch data[i] {
	case '"':
		return ScanString(data, i)
	case '{', '[':
		depth := 0
		for i < len(data) {
			switch data[i] {
			case '"':
				i = ScanString(data, i)
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
			i++
		}
		return i
	default:
		for i < len(data) {
			switch data[i] {
			case ',', '}', ']', ' ', '\t', '\n', '\r':
				return i
			}
			i++
		}
		return i
	}
}

// errMalformed means the scanner met input that is not well-formed JSON.
// Callers reach the scanner through TopObject, which checks json.Valid
// first, so this guards direct calls on bytes that were not checked.
var errMalformed = errors.New("malformed JSON")

// expect checks that data[i] is one of want and returns i.
func expect(data []byte, i int, want string) (int, error) {
	if i >= len(data) || !strings.ContainsRune(want, rune(data[i])) {
		return i, errMalformed
	}
	return i, nil
}

// ParseObject reads the object whose '{' is at open.
func ParseObject(data []byte, open int) (Object, error) {
	if open < 0 || open >= len(data) || data[open] != '{' {
		return Object{}, errors.New("not a JSON object")
	}
	obj := Object{Open: open}
	i := skipWS(data, open+1)
	if i < len(data) && data[i] == '}' {
		obj.Close = i
		return obj, nil
	}
	for {
		ks, err := expect(data, i, `"`)
		if err != nil {
			return obj, err
		}
		ke := ScanString(data, ks)
		var key string
		if err := json.Unmarshal(data[ks:ke], &key); err != nil {
			return obj, fmt.Errorf("read key: %w", err)
		}
		colon, err := expect(data, skipWS(data, ke), ":")
		if err != nil {
			return obj, err
		}
		vs := skipWS(data, colon+1)
		if vs >= len(data) {
			return obj, errMalformed
		}
		ve := scanValue(data, vs)
		obj.Members = append(obj.Members, Member{Key: key, KeyStart: ks, ValStart: vs, ValEnd: ve})
		i, err = expect(data, skipWS(data, ve), ",}")
		if err != nil {
			return obj, err
		}
		if data[i] == '}' {
			obj.Close = i
			return obj, nil
		}
		i = skipWS(data, i+1)
	}
}

// ParseArray reads the array whose '[' is at open.
func ParseArray(data []byte, open int) (Array, error) {
	if open < 0 || open >= len(data) || data[open] != '[' {
		return Array{}, errors.New("not a JSON array")
	}
	arr := Array{Open: open}
	i := skipWS(data, open+1)
	if i < len(data) && data[i] == ']' {
		arr.Close = i
		return arr, nil
	}
	for {
		if i >= len(data) {
			return arr, errMalformed
		}
		s := i
		e := scanValue(data, s)
		arr.Elements = append(arr.Elements, Element{Start: s, End: e})
		var err error
		i, err = expect(data, skipWS(data, e), ",]")
		if err != nil {
			return arr, err
		}
		if data[i] == ']' {
			arr.Close = i
			return arr, nil
		}
		i = skipWS(data, i+1)
	}
}

// Find returns the member named key. Two members with that name are an
// error: decoders disagree on which one wins, so the editor will not pick.
func (o Object) Find(key string) (Member, bool, error) {
	var found Member
	n := 0
	for _, m := range o.Members {
		if m.Key == key {
			found = m
			n++
		}
	}
	if n > 1 {
		return Member{}, false, fmt.Errorf("the file has %d %q keys in one object; remove the duplicates by hand", n, key)
	}
	return found, n == 1, nil
}

// Index returns the position of the member named key, or -1.
func (o Object) Index(key string) int {
	for i, m := range o.Members {
		if m.Key == key {
			return i
		}
	}
	return -1
}

// TopObject parses the document's top-level object.
func TopObject(data []byte) (Object, error) {
	if !json.Valid(data) {
		return Object{}, ErrNotJSON
	}
	i := skipWS(data, 0)
	if data[i] != '{' {
		return Object{}, errors.New("the file's top level is not a JSON object")
	}
	return ParseObject(data, i)
}

// lineIndent returns the whitespace that starts the line holding offset i.
func lineIndent(data []byte, i int) []byte {
	start := bytes.LastIndexByte(data[:i], '\n') + 1
	end := start
	for end < len(data) && (data[end] == ' ' || data[end] == '\t') {
		end++
	}
	return data[start:end]
}

// onOwnLine reports whether only whitespace precedes offset i on its line.
func onOwnLine(data []byte, i int) bool {
	start := bytes.LastIndexByte(data[:i], '\n') + 1
	return len(bytes.TrimLeft(data[start:i], " \t")) == 0
}

// indentUnit guesses the file's indent step from its first indented line.
// Two spaces when the file has none.
func indentUnit(data []byte) []byte {
	for _, line := range bytes.Split(data, []byte("\n")) {
		trimmed := bytes.TrimLeft(line, " \t")
		if n := len(line) - len(trimmed); n > 0 && len(trimmed) > 0 {
			return line[:n]
		}
	}
	return []byte("  ")
}

// newline is the file's line ending.
func newline(data []byte) string {
	if bytes.Contains(data, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

// render marshals v indented to sit at prefix, using the file's indent
// unit and line ending.
func render(v any, prefix, unit []byte, nl string) ([]byte, error) {
	b, err := json.MarshalIndent(v, string(prefix), string(unit))
	if err != nil {
		return nil, err
	}
	if nl != "\n" {
		b = bytes.ReplaceAll(b, []byte("\n"), []byte(nl))
	}
	return b, nil
}

// NewDocument renders v as the content of a new file: two-space indent
// and a final newline.
func NewDocument(v any) ([]byte, error) {
	doc, err := render(v, nil, []byte("  "), "\n")
	if err != nil {
		return nil, err
	}
	return append(doc, '\n'), nil
}

func splice(data []byte, start, end int, insert []byte) []byte {
	out := append([]byte{}, data[:start]...)
	out = append(out, insert...)
	return append(out, data[end:]...)
}

// InsertMember adds "key": value as the last member of obj.
func InsertMember(data []byte, obj Object, key string, value any) ([]byte, error) {
	keyJSON, err := json.Marshal(key)
	if err != nil {
		return nil, err
	}
	unit, nl := indentUnit(data), newline(data)
	if len(obj.Members) == 0 {
		parent := lineIndent(data, obj.Open)
		child := append(append([]byte{}, parent...), unit...)
		val, err := render(value, child, unit, nl)
		if err != nil {
			return nil, err
		}
		var b bytes.Buffer
		b.WriteString(nl)
		b.Write(child)
		b.Write(keyJSON)
		b.WriteString(": ")
		b.Write(val)
		b.WriteString(nl)
		b.Write(parent)
		return splice(data, obj.Open+1, obj.Close, b.Bytes()), nil
	}
	last := obj.Members[len(obj.Members)-1]
	var b bytes.Buffer
	b.WriteString(",")
	if onOwnLine(data, last.KeyStart) {
		ind := lineIndent(data, last.KeyStart)
		val, err := render(value, ind, unit, nl)
		if err != nil {
			return nil, err
		}
		b.WriteString(nl)
		b.Write(ind)
		b.Write(keyJSON)
		b.WriteString(": ")
		b.Write(val)
	} else {
		// A one-line object stays on one line.
		val, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		b.WriteString(" ")
		b.Write(keyJSON)
		b.WriteString(": ")
		b.Write(val)
	}
	return splice(data, last.ValEnd, last.ValEnd, b.Bytes()), nil
}

// ReplaceMember replaces the value of m with value, in the layout of the
// line m's key sits on.
func ReplaceMember(data []byte, m Member, value any) ([]byte, error) {
	val, err := renderAt(data, m.KeyStart, value)
	if err != nil {
		return nil, err
	}
	return splice(data, m.ValStart, m.ValEnd, val), nil
}

// RemoveMember deletes the member at index idx of obj, with its comma.
func RemoveMember(data []byte, obj Object, idx int) []byte {
	m := obj.Members[idx]
	switch {
	case idx+1 < len(obj.Members):
		return splice(data, m.KeyStart, obj.Members[idx+1].KeyStart, nil)
	case idx > 0:
		return splice(data, obj.Members[idx-1].ValEnd, m.ValEnd, nil)
	default:
		return splice(data, obj.Open+1, obj.Close, nil)
	}
}

// AppendElement adds value as the last element of arr.
func AppendElement(data []byte, arr Array, value any) ([]byte, error) {
	unit, nl := indentUnit(data), newline(data)
	if len(arr.Elements) == 0 {
		parent := lineIndent(data, arr.Open)
		child := append(append([]byte{}, parent...), unit...)
		val, err := render(value, child, unit, nl)
		if err != nil {
			return nil, err
		}
		var b bytes.Buffer
		b.WriteString(nl)
		b.Write(child)
		b.Write(val)
		b.WriteString(nl)
		b.Write(parent)
		return splice(data, arr.Open+1, arr.Close, b.Bytes()), nil
	}
	last := arr.Elements[len(arr.Elements)-1]
	var b bytes.Buffer
	b.WriteString(",")
	if onOwnLine(data, last.Start) {
		ind := lineIndent(data, last.Start)
		val, err := render(value, ind, unit, nl)
		if err != nil {
			return nil, err
		}
		b.WriteString(nl)
		b.Write(ind)
		b.Write(val)
	} else {
		// A one-line array stays on one line.
		val, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		b.WriteString(" ")
		b.Write(val)
	}
	return splice(data, last.End, last.End, b.Bytes()), nil
}

// ReplaceElement replaces element e with value, in the layout of the line
// e starts on.
func ReplaceElement(data []byte, e Element, value any) ([]byte, error) {
	val, err := renderAt(data, e.Start, value)
	if err != nil {
		return nil, err
	}
	return splice(data, e.Start, e.End, val), nil
}

// renderAt renders value for a position: indented to match the line when
// offset i starts its line, on one line otherwise.
func renderAt(data []byte, i int, value any) ([]byte, error) {
	if onOwnLine(data, i) {
		return render(value, lineIndent(data, i), indentUnit(data), newline(data))
	}
	return json.Marshal(value)
}

// RemoveElement deletes the element at index idx of arr, with its comma.
// Removing the only element leaves nothing between the brackets.
func RemoveElement(data []byte, arr Array, idx int) []byte {
	e := arr.Elements[idx]
	switch {
	case idx+1 < len(arr.Elements):
		return splice(data, e.Start, arr.Elements[idx+1].Start, nil)
	case idx > 0:
		return splice(data, arr.Elements[idx-1].End, e.End, nil)
	default:
		return splice(data, arr.Open+1, arr.Close, nil)
	}
}

// RawEqual compares two JSON texts by their decoded forms, so formatting
// and key order do not matter.
func RawEqual(x, y []byte) (bool, error) {
	var a, b any
	if err := json.Unmarshal(x, &a); err != nil {
		return false, err
	}
	if err := json.Unmarshal(y, &b); err != nil {
		return false, err
	}
	aj, err := json.Marshal(a)
	if err != nil {
		return false, err
	}
	bj, err := json.Marshal(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(aj, bj), nil
}

// ValueEqual compares raw JSON with a Go value by their decoded forms.
func ValueEqual(raw []byte, v any) (bool, error) {
	want, err := json.Marshal(v)
	if err != nil {
		return false, err
	}
	return RawEqual(raw, want)
}
