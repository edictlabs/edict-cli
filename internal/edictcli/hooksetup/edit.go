package hooksetup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/edictlabs/edict-cli/internal/edictcli/configfile"
)

// Every client keeps hooks as {"hooks": {"<event>": [<element>, ...]}},
// with an optional top-level "version" (Cursor, VS Code). Install adds
// edict's element to hooks[event] and uninstall removes it, through
// configfile's byte-preserving editor, so other hooks, other events,
// other settings and the file's layout stay as they were. Uninstall also
// drops an event array, and then a "hooks" object, that it leaves empty,
// so installing into a file without hooks and uninstalling again gives
// back the same bytes.

// Command is the hook command the installer writes for a client. It
// relies on edict being on the PATH the client runs hooks with.
func Command(id string) string { return "edict hook --client " + id }

// isEdictCommand reports whether cmd runs edict's hook for c: an edict
// executable (bare, or a path to it) followed by exactly the arguments
// Command writes, or an earlier documented form.
func (c Client) isEdictCommand(cmd string) bool {
	f := strings.Fields(cmd)
	if len(f) == 0 {
		return false
	}
	exe := f[0][strings.LastIndexAny(f[0], `/\`)+1:]
	if exe != "edict" && exe != "edict.exe" {
		return false
	}
	args := f[1:]
	forms := append([][]string{{"hook", "--client", c.ID}, {"hook", "--client=" + c.ID}}, c.legacyCommands...)
	for _, form := range forms {
		if slices.Equal(args, form) {
			return true
		}
	}
	return false
}

// handlerCommand is the command field of a hook handler.
type handlerCommand struct {
	Command string `json:"command"`
}

// isOurs reports whether an element of hooks[event] is edict's. For a
// grouped client the element is edict's when every handler in its group
// is; a group that mixes edict's handler with others is refused, since
// removing it would remove the others and keeping it would leave edict's.
func (c Client) isOurs(raw []byte) (bool, error) {
	if !c.grouped {
		var h handlerCommand
		if json.Unmarshal(raw, &h) != nil {
			return false, nil
		}
		return c.isEdictCommand(h.Command), nil
	}
	var g struct {
		Hooks []json.RawMessage `json:"hooks"`
	}
	if json.Unmarshal(raw, &g) != nil {
		return false, nil
	}
	n := 0
	for _, hr := range g.Hooks {
		var h handlerCommand
		if json.Unmarshal(hr, &h) == nil && c.isEdictCommand(h.Command) {
			n++
		}
	}
	switch {
	case n == 0:
		return false, nil
	case n == len(g.Hooks):
		return true, nil
	default:
		return false, fmt.Errorf("a matcher group under hooks.%s holds the edict hook together with other hooks; "+
			"move the edict hook to its own group or remove it by hand", c.event)
	}
}

// newDocument is the content of a file that did not exist.
func (c Client) newDocument(entry any) ([]byte, error) {
	hooks := map[string][]any{c.event: {entry}}
	if c.version != 0 {
		return configfile.NewDocument(struct {
			Version int              `json:"version"`
			Hooks   map[string][]any `json:"hooks"`
		}{c.version, hooks})
	}
	return configfile.NewDocument(struct {
		Hooks map[string][]any `json:"hooks"`
	}{hooks})
}

// located is the hooks object and event array of a document, as far as
// they exist.
type located struct {
	top      configfile.Object
	hooks    configfile.Object
	hasHooks bool
	events   configfile.Array
	hasEvent bool
}

// locate finds hooks and hooks[event] in a non-empty document.
func (c Client) locate(data []byte) (located, error) {
	var l located
	top, err := configfile.TopObject(data)
	if err != nil {
		return l, err
	}
	l.top = top
	hm, ok, err := top.Find("hooks")
	if err != nil || !ok {
		return l, err
	}
	if data[hm.ValStart] != '{' {
		return l, errors.New(`"hooks" in the file is not a JSON object`)
	}
	if l.hooks, err = configfile.ParseObject(data, hm.ValStart); err != nil {
		return l, err
	}
	l.hasHooks = true
	em, ok, err := l.hooks.Find(c.event)
	if err != nil || !ok {
		return l, err
	}
	if data[em.ValStart] != '[' {
		return l, fmt.Errorf("hooks.%s in the file is not a JSON array", c.event)
	}
	if l.events, err = configfile.ParseArray(data, em.ValStart); err != nil {
		return l, err
	}
	l.hasEvent = true
	return l, nil
}

// ours returns the indexes of edict's elements in the event array.
func (c Client) ours(data []byte, arr configfile.Array) ([]int, error) {
	var idx []int
	for i, e := range arr.Elements {
		ok, err := c.isOurs(data[e.Start:e.End])
		if err != nil {
			return nil, err
		}
		if ok {
			idx = append(idx, i)
		}
	}
	return idx, nil
}

// install makes edict's element in hooks[event] equal entry.
func (c Client) install(data []byte, entry any) ([]byte, configfile.Status, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		doc, err := c.newDocument(entry)
		if err != nil {
			return nil, configfile.Failed, err
		}
		return doc, configfile.Added, nil
	}
	l, err := c.locate(data)
	if err != nil {
		return nil, configfile.Failed, err
	}
	var out []byte
	switch {
	case !l.hasHooks:
		out, err = configfile.InsertMember(data, l.top, "hooks", map[string][]any{c.event: {entry}})
	case !l.hasEvent:
		out, err = configfile.InsertMember(data, l.hooks, c.event, []any{entry})
	default:
		idx, ierr := c.ours(data, l.events)
		if ierr != nil {
			return nil, configfile.Failed, ierr
		}
		switch len(idx) {
		case 0:
			out, err = configfile.AppendElement(data, l.events, entry)
		case 1:
			e := l.events.Elements[idx[0]]
			same, serr := configfile.ValueEqual(data[e.Start:e.End], entry)
			if serr != nil {
				return nil, configfile.Failed, serr
			}
			if same {
				return data, configfile.Unchanged, nil
			}
			out, err = configfile.ReplaceElement(data, e, entry)
			if err != nil {
				return nil, configfile.Failed, err
			}
			return out, configfile.Updated, nil
		default:
			return nil, configfile.Failed, fmt.Errorf("the file has %d edict hooks under hooks.%s; run edict hook uninstall, then install again", len(idx), c.event)
		}
	}
	if err != nil {
		return nil, configfile.Failed, err
	}
	return out, configfile.Added, nil
}

// uninstall removes every edict element from hooks[event], then an event
// array and a "hooks" object it left empty. remove reports that the file
// is edict's own and nothing but its version is left, so it can go.
func (c Client) uninstall(data []byte) (out []byte, remove bool, status configfile.Status, err error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return data, false, configfile.Absent, nil
	}
	removed := 0
	for {
		l, err := c.locate(data)
		if err != nil {
			return nil, false, configfile.Failed, err
		}
		if !l.hasEvent {
			break
		}
		idx, err := c.ours(data, l.events)
		if err != nil {
			return nil, false, configfile.Failed, err
		}
		if len(idx) == 0 {
			if len(l.events.Elements) == 0 && removed > 0 {
				data = configfile.RemoveMember(data, l.hooks, l.hooks.Index(c.event))
				continue
			}
			break
		}
		data = configfile.RemoveElement(data, l.events, idx[0])
		removed++
	}
	if removed == 0 {
		return data, false, configfile.Absent, nil
	}
	l, err := c.locate(data)
	if err != nil {
		return nil, false, configfile.Failed, err
	}
	if l.hasHooks && len(l.hooks.Members) == 0 {
		data = configfile.RemoveMember(data, l.top, l.top.Index("hooks"))
	}
	if c.owned {
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(data, &doc); err != nil {
			return nil, false, configfile.Failed, err
		}
		delete(doc, "version")
		remove = len(doc) == 0
	}
	return data, remove, configfile.Removed, nil
}

// verify checks an edit by decoding both versions: every top-level key
// but "hooks", every event but c.event, and every element of c.event that
// is not edict's must be unchanged, in order; after an install edict's
// element is exactly entry, after an uninstall there is none. "version" may
// appear only in a new file and go only with a removed one.
func (c Client) verify(oldData, newData []byte, entry any, installing bool) error {
	before, err := c.decode(oldData)
	if err != nil {
		return err
	}
	after, err := c.decode(newData)
	if err != nil {
		return err
	}
	versionMayChange := len(bytes.TrimSpace(oldData)) == 0 || len(newData) == 0
	if err := sameKeys(before.top, after.top, "hooks", versionMayChange); err != nil {
		return err
	}
	if err := sameKeys(before.hooks, after.hooks, c.event, false); err != nil {
		return fmt.Errorf("hooks: %w", err)
	}
	if len(before.others) != len(after.others) {
		return fmt.Errorf("the edit changed the other hooks under hooks.%s", c.event)
	}
	for i := range before.others {
		same, err := configfile.RawEqual(before.others[i], after.others[i])
		if err != nil {
			return err
		}
		if !same {
			return fmt.Errorf("the edit changed the other hooks under hooks.%s", c.event)
		}
	}
	if !installing {
		if len(after.ours) != 0 {
			return errors.New("the edict hook is still present")
		}
		return nil
	}
	if len(after.ours) != 1 {
		return fmt.Errorf("want one edict hook after the edit, found %d", len(after.ours))
	}
	same, err := configfile.ValueEqual(after.ours[0], entry)
	if err != nil {
		return err
	}
	if !same {
		return errors.New("the edict hook differs from the one intended")
	}
	return nil
}

// decoded is a document split for verify.
type decoded struct {
	top, hooks map[string]json.RawMessage
	// others and ours are the elements of hooks[event] that are not, and
	// are, edict's.
	others, ours []json.RawMessage
}

func (c Client) decode(data []byte) (decoded, error) {
	d := decoded{top: map[string]json.RawMessage{}, hooks: map[string]json.RawMessage{}}
	if len(bytes.TrimSpace(data)) == 0 {
		return d, nil
	}
	if err := json.Unmarshal(data, &d.top); err != nil {
		return d, err
	}
	if raw, ok := d.top["hooks"]; ok {
		if err := json.Unmarshal(raw, &d.hooks); err != nil {
			return d, err
		}
	}
	if raw, ok := d.hooks[c.event]; ok {
		var elems []json.RawMessage
		if err := json.Unmarshal(raw, &elems); err != nil {
			return d, err
		}
		for _, e := range elems {
			ok, err := c.isOurs(e)
			if err != nil {
				return d, err
			}
			if ok {
				d.ours = append(d.ours, e)
			} else {
				d.others = append(d.others, e)
			}
		}
	}
	return d, nil
}

// sameKeys checks that a and b hold the same keys with the same values,
// ignoring skip, and "version" too when version is true.
func sameKeys(a, b map[string]json.RawMessage, skip string, version bool) error {
	ignored := func(k string) bool { return k == skip || (version && k == "version") }
	for k, av := range a {
		if ignored(k) {
			continue
		}
		bv, ok := b[k]
		if !ok {
			return fmt.Errorf("the edit dropped %q", k)
		}
		same, err := configfile.RawEqual(av, bv)
		if err != nil {
			return err
		}
		if !same {
			return fmt.Errorf("the edit changed %q", k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok && !ignored(k) {
			return fmt.Errorf("the edit added %q", k)
		}
	}
	return nil
}

// keep is the set of string values a diff may show: those of the entry
// edict writes, and the command of any edict handler found in either
// version. Everything else, such as another hook's command or an env
// value someone added to edict's entry, is redacted.
func (c Client) keep(entry any, docs ...[]byte) map[string]bool {
	keep := map[string]bool{}
	if raw, err := json.Marshal(entry); err == nil {
		var v any
		if json.Unmarshal(raw, &v) == nil {
			collectStrings(v, keep)
		}
	}
	for _, data := range docs {
		d, err := c.decode(data)
		if err != nil {
			continue
		}
		for _, e := range d.ours {
			for _, cmd := range handlerCommands(e) {
				if c.isEdictCommand(cmd) {
					keep[cmd] = true
				}
			}
		}
	}
	return keep
}

// handlerCommands returns the command of an element that is a handler,
// or of each handler in an element that is a matcher group.
func handlerCommands(raw []byte) []string {
	var v struct {
		Command string            `json:"command"`
		Hooks   []json.RawMessage `json:"hooks"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	out := []string{v.Command}
	for _, h := range v.Hooks {
		var hc handlerCommand
		if json.Unmarshal(h, &hc) == nil {
			out = append(out, hc.Command)
		}
	}
	return out
}

func collectStrings(v any, into map[string]bool) {
	switch t := v.(type) {
	case string:
		into[t] = true
	case []any:
		for _, e := range t {
			collectStrings(e, into)
		}
	case map[string]any:
		for _, e := range t {
			collectStrings(e, into)
		}
	}
}
