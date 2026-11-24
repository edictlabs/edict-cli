package preflight

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"strconv"
	"strings"
	"testing"
)

// reportFixture is a run that finds an AWS profile, two Terraform host
// tokens, the AWS credentials file and an instance role, cannot stat the
// kubeconfig, and, with identity, resolves an IAM user. Every value is the
// sentinel, and the home directory and hosts are distinctive so a leak of
// either is caught.
func reportFixture(t *testing.T, identity bool) Report {
	t.Helper()
	fsys := &statOnlyFS{
		exists: map[string]bool{homePath(".aws", "credentials"): true},
		errs:   map[string]error{homePath(".kube", "config"): fs.ErrPermission},
	}
	r := Check(context.Background(), Options{
		Env: fakeEnv{
			"AWS_PROFILE":                    sentinel,
			"TF_TOKEN_app.terraform.io":      sentinel,
			"TF_TOKEN_tfe.corp.example.test": sentinel,
		},
		FS:       fsys,
		Home:     home,
		Metadata: fakeProbe{attached: true},
		Identity: identity,
		Runner:   fakeRunner{out: identityJSON},
	})
	if r.IdentityError != "" {
		t.Fatalf("identity error: %s", r.IdentityError)
	}
	return r
}

// The golden payload: names and sources only, sorted as the server stores
// them, TF_TOKEN_ hosts collapsed to TF_TOKEN_*, and the identity because
// --identity was used.
const goldenPayload = `{"result":"governed_path","found":[` +
	`{"source":"environment","name":"AWS_PROFILE"},` +
	`{"source":"environment","name":"TF_TOKEN_*"},` +
	`{"source":"file","name":"~/.aws/credentials"},` +
	`{"source":"identity","name":"aws CLI"},` +
	`{"source":"metadata","name":"EC2 instance role"}],` +
	`"unchecked":[{"source":"file","name":"~/.kube/config"}],` +
	`"identity":{"account":"123456789012","arn":"arn:aws:iam::123456789012:user/dev"},` +
	`"cli_version":"1.4.0"}`

// goldenFragment is goldenPayload as the CLI encodes it. The web page's
// decoder test decodes this same string, so the two stay byte-compatible; change both together.
const goldenFragment = "r=eyJyZXN1bHQiOiJnb3Zlcm5lZF9wYXRoIiwiZm91bmQiOlt7InNvdXJjZSI6ImVudmlyb25tZW50IiwibmFtZSI6IkFXU19QUk9GSUxFIn0seyJzb3VyY2UiOiJlbnZpcm9ubWVudCIsIm5hbWUiOiJURl9UT0tFTl8qIn0seyJzb3VyY2UiOiJmaWxlIiwibmFtZSI6In4vLmF3cy9jcmVkZW50aWFscyJ9LHsic291cmNlIjoiaWRlbnRpdHkiLCJuYW1lIjoiYXdzIENMSSJ9LHsic291cmNlIjoibWV0YWRhdGEiLCJuYW1lIjoiRUMyIGluc3RhbmNlIHJvbGUifV0sInVuY2hlY2tlZCI6W3sic291cmNlIjoiZmlsZSIsIm5hbWUiOiJ-Ly5rdWJlL2NvbmZpZyJ9XSwiaWRlbnRpdHkiOnsiYWNjb3VudCI6IjEyMzQ1Njc4OTAxMiIsImFybiI6ImFybjphd3M6aWFtOjoxMjM0NTY3ODkwMTI6dXNlci9kZXYifSwiY2xpX3ZlcnNpb24iOiIxLjQuMCJ9"

func TestPayload_Golden(t *testing.T) {
	r := reportFixture(t, true)
	p := NewPayload(r, true, "1.4.0")
	got, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != goldenPayload {
		t.Errorf("payload\n got %s\nwant %s", got, goldenPayload)
	}
	frag, err := p.Fragment()
	if err != nil {
		t.Fatal(err)
	}
	if frag != "r="+base64.RawURLEncoding.EncodeToString([]byte(goldenPayload)) || frag != goldenFragment {
		t.Errorf("fragment = %s", frag)
	}
	link, err := ReportURL("https://platform.edictlabs.ai", p)
	if err != nil || link != "https://platform.edictlabs.ai/lane/preflight/report#"+goldenFragment {
		t.Errorf("ReportURL = %q, %v", link, err)
	}
}

// decodeFragment reads a fragment back as the web page does: base64url of
// one JSON object whose only fields are the five a report carries.
func decodeFragment(t *testing.T, frag string) (string, map[string]json.RawMessage) {
	t.Helper()
	enc, ok := strings.CutPrefix(frag, "r=")
	if !ok {
		t.Fatalf("fragment %q does not start with r=", frag)
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		t.Fatalf("not base64url: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("not a JSON object: %v", err)
	}
	for k := range fields {
		switch k {
		case "result", "found", "unchecked", "identity", "cli_version":
		default:
			t.Errorf("payload carries field %q", k)
		}
	}
	return string(raw), fields
}

func TestPayload_CarriesNoValuePathHostRoleOrDetail(t *testing.T) {
	// The metadata probe and identity check fail here, so the report has
	// reason and identity error text; neither may be carried.
	failing := Check(context.Background(), Options{
		Env:      fakeEnv{"TF_TOKEN_app.terraform.io": sentinel},
		FS:       &statOnlyFS{errs: map[string]error{homePath(".aws", "config"): fs.ErrPermission}},
		Home:     home,
		Metadata: fakeProbe{err: errors.New("metadata service timed out at 169.254.169.254")},
		Identity: true,
		Runner:   fakeRunner{out: `{"Account":"bad"}`},
	})
	if failing.IdentityError == "" {
		t.Fatal("want an identity error in the fixture")
	}
	withRole := reportFixture(t, true)
	withRole.Identity.ARN = "arn:aws:sts::123456789012:assumed-role/ProdAdminRole/dev-session"
	cases := map[string]Report{
		"found, identity not shared": reportFixture(t, true),
		"role ARN, not shared":       withRole,
		"failed checks":              failing,
	}
	for name, r := range cases {
		p := NewPayload(r, false, "1.4.0")
		frag, err := p.Fragment()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, fields := decodeFragment(t, frag)
		forbidden := []string{
			sentinel, home, "/home/", "app.terraform.io", "tfe.corp.example.test", "terraform.io",
			"ProdAdminRole", "dev-session", "user/dev", "123456789012", "arn:", "identity_error",
			`"detail"`, `"reason"`,
		}
		for _, f := range r.Found {
			forbidden = append(forbidden, f.Detail)
		}
		for _, u := range r.Unchecked {
			forbidden = append(forbidden, u.Reason)
		}
		if r.IdentityError != "" {
			forbidden = append(forbidden, r.IdentityError)
		}
		for _, s := range forbidden {
			if s != "" && strings.Contains(raw, s) {
				t.Errorf("%s: payload contains %q:\n%s", name, s, raw)
			}
		}
		if _, ok := fields["identity"]; ok {
			t.Errorf("%s: identity sent without --identity", name)
		}
	}
	// The identity error never travels, even with --identity.
	raw, fields := decodeFragment(t, mustFragment(t, NewPayload(failing, true, "1.4.0")))
	if strings.Contains(raw, failing.IdentityError) || strings.Contains(raw, "identity_error") {
		t.Errorf("identity error sent: %s", raw)
	}
	if _, ok := fields["identity"]; ok {
		t.Errorf("identity sent for a failed identity check: %s", raw)
	}
}

func mustFragment(t *testing.T, p Payload) string {
	t.Helper()
	frag, err := p.Fragment()
	if err != nil {
		t.Fatal(err)
	}
	return frag
}

func TestPayload_IdentityOnlyWhenShared(t *testing.T) {
	r := reportFixture(t, true)
	if p := NewPayload(r, true, "dev"); p.Identity == nil || p.Identity.ARN != "arn:aws:iam::123456789012:user/dev" {
		t.Errorf("shared identity = %+v", p.Identity)
	}
	if p := NewPayload(r, false, "dev"); p.Identity != nil {
		t.Errorf("identity without --identity = %+v", p.Identity)
	}
	// The payload's identity is a copy: changing it leaves the report alone.
	p := NewPayload(r, true, "dev")
	p.Identity.ARN = "changed"
	if r.Identity.ARN == "changed" {
		t.Error("payload shares the report's identity")
	}
}

func TestPayload_EmptyListsAreArrays(t *testing.T) {
	r := Check(context.Background(), Options{Env: fakeEnv{}, FS: &statOnlyFS{}, Home: home, Metadata: fakeProbe{}})
	if r.Result != Keyless {
		t.Fatalf("result = %s", r.Result)
	}
	raw, _ := decodeFragment(t, mustFragment(t, NewPayload(r, true, "dev")))
	if raw != `{"result":"keyless","found":[],"unchecked":[],"cli_version":"dev"}` {
		t.Errorf("keyless payload = %s", raw)
	}
}

// The largest report the CLI can produce fits the page's caps with room to
// spare: every variable, many TF_TOKEN_ hosts, every file, the instance
// role and an identity with the longest ARN the server accepts.
func TestPayload_LargestReportFitsTheCaps(t *testing.T) {
	r := Report{Result: GovernedPath, Found: []Finding{}, Unchecked: []Unchecked{}}
	for _, v := range envVars {
		r.Found = append(r.Found, Finding{Source: SourceEnvironment, Name: v.name, Detail: v.detail})
	}
	for i := range 500 {
		r.Found = append(r.Found, Finding{Source: SourceEnvironment, Name: "TF_TOKEN_host" + strconv.Itoa(i) + ".example.test"})
	}
	for _, f := range credFiles {
		r.Found = append(r.Found, Finding{Source: SourceFile, Name: f.display, Detail: f.detail})
	}
	r.Found = append(r.Found, Finding{Source: SourceMetadata, Name: imdsName}, Finding{Source: SourceIdentity, Name: "aws CLI"})
	arn := "arn:aws-abcd-efgh:iam::123456789012:user/pp/" + strings.Repeat("p/", 254) + strings.Repeat("u", 64)
	if len(arn) != 4+13+6+12+5+512+64 {
		t.Fatalf("ARN length %d, want the server's maximum", len(arn))
	}
	r.Identity = &Identity{Account: "123456789012", ARN: arn}

	p := NewPayload(r, true, strings.Repeat("9", 64))
	if want := len(envVars) + 1 + len(credFiles) + 2; len(p.Found) != want || len(p.Found) > 64 {
		t.Errorf("found has %d entries, want %d and at most the server's 64", len(p.Found), want)
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	frag := mustFragment(t, p)
	if len(b) > MaxReportBytes/2 || len(frag)-2 > MaxFragmentChars/2 {
		t.Errorf("largest report is %d bytes, %d encoded; want well under %d and %d", len(b), len(frag)-2, MaxReportBytes, MaxFragmentChars)
	}
}

func TestPayload_RefusesOverTheCaps(t *testing.T) {
	// The web page's caps (MAX_REPORT_BYTES and MAX_FRAGMENT_CHARS on the
	// report page): 16 KiB, and that many bytes in base64.
	if MaxReportBytes != 16384 || MaxFragmentChars != 21848 {
		t.Fatalf("caps = %d, %d; want the web page's 16384 and 21848", MaxReportBytes, MaxFragmentChars)
	}
	p := Payload{Result: Keyless, Found: []PayloadEntry{}, Unchecked: []PayloadEntry{}, CLIVersion: strings.Repeat("v", MaxReportBytes)}
	if _, err := p.Fragment(); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Errorf("oversized payload: err = %v", err)
	}
	if _, err := ReportURL("https://platform.edictlabs.ai", p); err == nil {
		t.Error("ReportURL accepted an oversized payload")
	}
	// Exactly at the byte cap is accepted, and its encoding is within the
	// fragment cap.
	empty, err := json.Marshal(Payload{Result: Keyless, Found: []PayloadEntry{}, Unchecked: []PayloadEntry{}})
	if err != nil {
		t.Fatal(err)
	}
	p.CLIVersion = strings.Repeat("v", MaxReportBytes-len(empty))
	frag, err := p.Fragment()
	if err != nil || len(frag)-2 > MaxFragmentChars {
		t.Errorf("payload at the cap: %d chars, err = %v", len(frag)-2, err)
	}
}

// report.go builds a link and nothing more: it imports no network, process
// or file package, so --report cannot send anything itself.
func TestReportSourceMakesNoRequest(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "report.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{`"encoding/base64"`: true, `"encoding/json"`: true, `"fmt"`: true, `"sort"`: true, `"strings"`: true}
	for _, imp := range f.Imports {
		if !allowed[imp.Path.Value] {
			t.Errorf("report.go imports %s", imp.Path.Value)
		}
	}
}
