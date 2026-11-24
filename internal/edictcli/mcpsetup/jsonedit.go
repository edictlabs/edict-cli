package mcpsetup

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/edictlabs/edict-cli/internal/edictcli/configfile"
)

// setEntry and deleteEntry change one member of one object in a client's
// JSON config through configfile's byte-preserving editor, so other
// servers, other settings, key order, indentation and line endings stay as
// they were. Every edit is checked by decoding the result.

// setEntry makes container[name] equal value, adding the container if it
// is missing. It returns the new document and what changed: Added,
// Updated or Unchanged.
func setEntry(data []byte, container, name string, value any) ([]byte, Status, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		doc, err := configfile.NewDocument(map[string]any{container: map[string]any{name: value}})
		if err != nil {
			return nil, Failed, err
		}
		return doc, Added, nil
	}
	top, err := configfile.TopObject(data)
	if err != nil {
		return nil, Failed, err
	}
	cm, ok, err := top.Find(container)
	if err != nil {
		return nil, Failed, err
	}
	if !ok {
		out, err := configfile.InsertMember(data, top, container, map[string]any{name: value})
		if err != nil {
			return nil, Failed, err
		}
		return out, Added, nil
	}
	if data[cm.ValStart] != '{' {
		return nil, Failed, fmt.Errorf("%q in the file is not a JSON object", container)
	}
	servers, err := configfile.ParseObject(data, cm.ValStart)
	if err != nil {
		return nil, Failed, err
	}
	em, ok, err := servers.Find(name)
	if err != nil {
		return nil, Failed, err
	}
	if !ok {
		out, err := configfile.InsertMember(data, servers, name, value)
		if err != nil {
			return nil, Failed, err
		}
		return out, Added, nil
	}
	same, err := configfile.ValueEqual(data[em.ValStart:em.ValEnd], value)
	if err != nil {
		return nil, Failed, err
	}
	if same {
		return data, Unchanged, nil
	}
	out, err := configfile.ReplaceMember(data, em, value)
	if err != nil {
		return nil, Failed, err
	}
	return out, Updated, nil
}

// deleteEntry removes container[name]. The container itself stays, since
// the client created it and may expect it. It returns Removed or Absent.
func deleteEntry(data []byte, container, name string) ([]byte, Status, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return data, Absent, nil
	}
	top, err := configfile.TopObject(data)
	if err != nil {
		return nil, Failed, err
	}
	cm, ok, err := top.Find(container)
	if err != nil {
		return nil, Failed, err
	}
	if !ok {
		return data, Absent, nil
	}
	if data[cm.ValStart] != '{' {
		return nil, Failed, fmt.Errorf("%q in the file is not a JSON object", container)
	}
	servers, err := configfile.ParseObject(data, cm.ValStart)
	if err != nil {
		return nil, Failed, err
	}
	_, ok, err = servers.Find(name)
	if err != nil {
		return nil, Failed, err
	}
	if !ok {
		return data, Absent, nil
	}
	return configfile.RemoveMember(data, servers, servers.Index(name)), Removed, nil
}

// othersPreserved checks that an edit changed nothing but
// container[name]: every other top-level key, and every other entry in
// the container, decodes the same before and after.
func othersPreserved(oldData, newData []byte, container, name string) error {
	if len(bytes.TrimSpace(oldData)) == 0 {
		return nil
	}
	var before, after map[string]json.RawMessage
	if err := json.Unmarshal(oldData, &before); err != nil {
		return err
	}
	if err := json.Unmarshal(newData, &after); err != nil {
		return err
	}
	if err := sameExcept(before, after, container); err != nil {
		return err
	}
	if _, ok := before[container]; !ok {
		return nil
	}
	var bs, as map[string]json.RawMessage
	if err := json.Unmarshal(before[container], &bs); err != nil {
		return err
	}
	if err := json.Unmarshal(after[container], &as); err != nil {
		return err
	}
	return sameExcept(bs, as, name)
}

// sameExcept checks that a and b hold the same keys with the same values,
// ignoring skip.
func sameExcept(a, b map[string]json.RawMessage, skip string) error {
	for k, av := range a {
		if k == skip {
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
		if _, ok := a[k]; !ok && k != skip {
			return fmt.Errorf("the edit added %q", k)
		}
	}
	return nil
}

// lookupEntry decodes container[name] from a document, for verifying an
// edit. found is false when either is missing.
func lookupEntry(data []byte, container, name string) (json.RawMessage, bool, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, false, err
	}
	raw, ok := doc[container]
	if !ok {
		return nil, false, nil
	}
	var servers map[string]json.RawMessage
	if err := json.Unmarshal(raw, &servers); err != nil {
		return nil, false, err
	}
	e, ok := servers[name]
	return e, ok, nil
}
