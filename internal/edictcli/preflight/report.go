package preflight

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// edict preflight --report hands a report to the Edict web app without the
// CLI making any network request: it puts the payload below in the fragment
// of <origin>/lane/preflight/report#r=<base64url(json)> and opens that page.
// Browsers never send a fragment to a server, so the report reaches Edict
// only when the signed-in developer presses Send on that page, which posts
// it with the web session to the Edict API.
//
// The payload carries what the server stores and nothing else, sanitized as
// the server sanitizes it: each entry is a source and a name, with the
// detail and reason text dropped; a TF_TOKEN_<host> name is sent as
// TF_TOKEN_*, so the host never leaves the machine; the identity is included
// only when the developer ran with --identity; and the identity error is
// never included.

// ReportPath is the web page that confirms and sends a report.
const ReportPath = "/lane/preflight/report"

// MaxReportBytes is the server's body cap (maxPreflightReportBody) and the
// web page's cap on the decoded fragment (MAX_REPORT_BYTES).
// MaxFragmentChars is the page's cap on the encoded report
// (MAX_FRAGMENT_CHARS): MaxReportBytes base64 encoded.
const (
	MaxReportBytes   = 16 << 10
	MaxFragmentChars = (MaxReportBytes + 2) / 3 * 4
)

// PayloadEntry is one finding or unchecked check as a report carries it.
type PayloadEntry struct {
	Source Source `json:"source"`
	Name   string `json:"name"`
}

// Payload is the report the confirm page shows and sends: exactly the
// fields the server accepts.
type Payload struct {
	Result     Result         `json:"result"`
	Found      []PayloadEntry `json:"found"`
	Unchecked  []PayloadEntry `json:"unchecked"`
	Identity   *Identity      `json:"identity,omitempty"`
	CLIVersion string         `json:"cli_version"`
}

// NewPayload builds the payload for r. shareIdentity is whether the
// developer ran with --identity; without it no identity is included even
// if r carries one.
func NewPayload(r Report, shareIdentity bool, cliVersion string) Payload {
	p := Payload{
		Result:     r.Result,
		Found:      payloadEntries(len(r.Found), func(i int) (Source, string) { return r.Found[i].Source, r.Found[i].Name }),
		Unchecked:  payloadEntries(len(r.Unchecked), func(i int) (Source, string) { return r.Unchecked[i].Source, r.Unchecked[i].Name }),
		CLIVersion: cliVersion,
	}
	if shareIdentity && r.Identity != nil {
		p.Identity = &Identity{Account: r.Identity.Account, ARN: r.Identity.ARN}
	}
	return p
}

// payloadEntries keeps each entry's source and name, sends every member of
// an environment variable prefix family (TF_TOKEN_<host>) as one entry
// named <prefix>*, and sorts by source and name as the server stores them.
func payloadEntries(n int, at func(int) (Source, string)) []PayloadEntry {
	out := make([]PayloadEntry, 0, n)
	seen := make(map[PayloadEntry]bool, n)
	for i := range n {
		source, name := at(i)
		e := PayloadEntry{Source: source, Name: payloadName(source, name)}
		if seen[e] {
			continue
		}
		seen[e] = true
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Source != out[j].Source {
			return out[i].Source < out[j].Source
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// payloadName is the name a report carries: a prefix family member's
// suffix names a host, so it is replaced with "*".
func payloadName(source Source, name string) string {
	if source != SourceEnvironment {
		return name
	}
	for _, p := range envPrefixes {
		if len(name) > len(p.name) && strings.HasPrefix(name, p.name) {
			return p.name + "*"
		}
	}
	return name
}

// Fragment returns the URL fragment that carries p, "r=<base64url(json)>",
// without the leading "#". It refuses a payload over the page's caps, which
// the page would refuse in turn.
func (p Payload) Fragment() (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("encode the report: %w", err)
	}
	if len(b) > MaxReportBytes {
		return "", fmt.Errorf("the report is %d bytes, over the %d bytes Edict accepts", len(b), MaxReportBytes)
	}
	enc := base64.RawURLEncoding.EncodeToString(b)
	if len(enc) > MaxFragmentChars {
		return "", fmt.Errorf("the encoded report is %d characters, over the %d Edict accepts", len(enc), MaxFragmentChars)
	}
	return "r=" + enc, nil
}

// ReportURL returns the confirm page URL that carries p. origin must already
// be validated (mcpsetup.Origin): scheme and host, no path.
func ReportURL(origin string, p Payload) (string, error) {
	frag, err := p.Fragment()
	if err != nil {
		return "", err
	}
	return origin + ReportPath + "#" + frag, nil
}
