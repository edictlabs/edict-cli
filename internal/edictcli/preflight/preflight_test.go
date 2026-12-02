package preflight

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// sentinel stands in for a secret. No output may ever contain it.
const sentinel = "SENTINEL-SECRET-VALUE-do-not-print"

type fakeEnv map[string]string

func (e fakeEnv) IsSet(name string) bool { return e[name] != "" }

func (e fakeEnv) Names() []string {
	out := make([]string, 0, len(e))
	for k := range e {
		out = append(out, k)
	}
	return out
}

// statOnlyFS answers Stat from a set of existing paths and records every
// path asked about.
type statOnlyFS struct {
	exists map[string]bool
	errs   map[string]error
	asked  []string
}

func (f *statOnlyFS) Stat(path string) (fs.FileInfo, error) {
	f.asked = append(f.asked, path)
	if err, ok := f.errs[path]; ok {
		return nil, &fs.PathError{Op: "stat", Path: path, Err: err}
	}
	if f.exists[path] {
		return fakeInfo{name: filepath.Base(path)}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: path, Err: fs.ErrNotExist}
}

type fakeInfo struct{ name string }

func (i fakeInfo) Name() string       { return i.name }
func (i fakeInfo) Size() int64        { return 0 }
func (i fakeInfo) Mode() fs.FileMode  { return 0 }
func (i fakeInfo) ModTime() time.Time { return time.Time{} }
func (i fakeInfo) IsDir() bool        { return false }
func (i fakeInfo) Sys() any           { return nil }

type fakeProbe struct {
	attached bool
	err      error
}

func (p fakeProbe) InstanceRoleAttached(context.Context) (bool, error) { return p.attached, p.err }

const home = "/home/dev"

func homePath(rel ...string) string { return filepath.Join(append([]string{home}, rel...)...) }

func names(fs []Finding) []string {
	out := make([]string, 0, len(fs))
	for _, f := range fs {
		out = append(out, f.Name)
	}
	return out
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name        string
		env         fakeEnv
		files       []string
		statErrs    map[string]error
		home        string
		probe       fakeProbe
		wantResult  Result
		wantFound   []string
		wantUncheck []string
	}{
		{name: "clean machine", home: home, wantResult: Keyless, wantFound: []string{}, wantUncheck: []string{}},
		{name: "empty value is not set", home: home, env: fakeEnv{"AWS_ACCESS_KEY_ID": ""}, wantResult: Keyless, wantFound: []string{}, wantUncheck: []string{}},
		{
			name: "static keys", home: home,
			env:        fakeEnv{"AWS_ACCESS_KEY_ID": sentinel, "AWS_SECRET_ACCESS_KEY": sentinel, "AWS_REGION": "us-east-1"},
			wantResult: GovernedPath, wantFound: []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"}, wantUncheck: []string{},
		},
		{
			name: "ci and terraform tokens", home: home,
			env:        fakeEnv{"GITHUB_TOKEN": sentinel, "TF_TOKEN_app_terraform_io": sentinel, "TF_TOKEN_": sentinel},
			wantResult: GovernedPath, wantFound: []string{"GITHUB_TOKEN", "TF_TOKEN_app_terraform_io"}, wantUncheck: []string{},
		},
		{
			name: "aws files", home: home,
			files:      []string{homePath(".aws", "credentials"), homePath(".aws", "config"), homePath(".aws", "sso", "cache")},
			wantResult: GovernedPath, wantFound: []string{"~/.aws/credentials", "~/.aws/config", "~/.aws/sso/cache"}, wantUncheck: []string{},
		},
		{
			name: "instance role", home: home, probe: fakeProbe{attached: true},
			wantResult: GovernedPath, wantFound: []string{imdsName}, wantUncheck: []string{},
		},
		{
			name: "stat denied is unchecked", home: home,
			statErrs:   map[string]error{homePath(".aws", "credentials"): fs.ErrPermission},
			wantResult: Incomplete, wantFound: []string{}, wantUncheck: []string{"~/.aws/credentials"},
		},
		{
			name: "metadata error is unchecked", home: home, probe: fakeProbe{err: errors.New("metadata service answered HTTP 500")},
			wantResult: Incomplete, wantFound: []string{}, wantUncheck: []string{imdsName},
		},
		{
			name: "no home", home: "",
			wantResult: Incomplete, wantFound: []string{},
			wantUncheck: allFiles(),
		},
		{
			name: "found wins over unchecked", home: "", env: fakeEnv{"AWS_PROFILE": "prod"},
			wantResult: GovernedPath, wantFound: []string{"AWS_PROFILE"},
			wantUncheck: allFiles(),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sfs := &statOnlyFS{exists: map[string]bool{}, errs: tc.statErrs}
			for _, f := range tc.files {
				sfs.exists[f] = true
			}
			env := tc.env
			if env == nil {
				env = fakeEnv{}
			}
			r := Check(context.Background(), Options{Env: env, FS: sfs, Home: tc.home, Metadata: tc.probe})
			if r.Result != tc.wantResult {
				t.Errorf("result = %q, want %q", r.Result, tc.wantResult)
			}
			if got := names(r.Found); !reflect.DeepEqual(got, tc.wantFound) {
				t.Errorf("found = %v, want %v", got, tc.wantFound)
			}
			var unchecked []string
			for _, u := range r.Unchecked {
				unchecked = append(unchecked, u.Name)
			}
			if unchecked == nil {
				unchecked = []string{}
			}
			if !reflect.DeepEqual(unchecked, tc.wantUncheck) {
				t.Errorf("unchecked = %v, want %v", unchecked, tc.wantUncheck)
			}
			assertNoSentinel(t, r)
		})
	}
}

// TestSkipMetadata: a skipped check is reported, so a skip can never make
// an EC2 host with a role look keyless.
func TestSkipMetadata(t *testing.T) {
	r := Check(context.Background(), Options{
		Env: fakeEnv{}, FS: &statOnlyFS{}, Home: home,
		Metadata: fakeProbe{attached: true}, SkipMetadata: true,
	})
	if r.Result != Incomplete || len(r.Unchecked) != 1 || r.Unchecked[0].Name != imdsName || r.Unchecked[0].Reason != "skipped with --no-metadata" {
		t.Fatalf("report = %+v, want incomplete with the skipped metadata check", r)
	}
}

func allFiles() []string {
	out := make([]string, 0, len(credFiles))
	for _, f := range credFiles {
		out = append(out, f.display)
	}
	return out
}

// TestStatFSHasOnlyStat pins the file access preflight has: one method,
// Stat. Adding Open or ReadFile to the interface fails here.
func TestStatFSHasOnlyStat(t *testing.T) {
	typ := reflect.TypeFor[StatFS]()
	if typ.NumMethod() != 1 || typ.Method(0).Name != "Stat" {
		t.Fatalf("StatFS must have exactly one method, Stat; has %d", typ.NumMethod())
	}
}

// TestSourceNeverReadsContents scans this package's non-test source. No
// call may open or read a file, and an environment value may be looked
// up only where it is compared with "" and dropped.
func TestSourceNeverReadsContents(t *testing.T) {
	forbidden := map[string]bool{
		"os.Open": true, "os.OpenFile": true, "os.ReadFile": true, "os.ReadDir": true,
		"os.Getenv": true, "os.DirFS": true, "os.OpenRoot": true, "os.OpenInRoot": true,
		"fs.ReadFile": true, "fs.ReadDir": true, "fs.WalkDir": true, "fs.Sub": true,
		"filepath.Walk": true, "filepath.WalkDir": true, "filepath.Glob": true,
		"ioutil.ReadFile": true, "ioutil.ReadDir": true,
	}
	// Calls allowed only inside one named function.
	allowedIn := map[string]string{
		"os.LookupEnv": "IsSet",
		"os.Environ":   "Names",
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		checked++
		for _, decl := range f.Decls {
			fn, _ := decl.(*ast.FuncDecl)
			ast.Inspect(decl, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, ok := sel.X.(*ast.Ident)
				if !ok {
					return true
				}
				call := pkg.Name + "." + sel.Sel.Name
				if forbidden[call] {
					t.Errorf("%s: %s is not allowed in preflight", fset.Position(sel.Pos()), call)
				}
				if want, ok := allowedIn[call]; ok && (fn == nil || fn.Name.Name != want) {
					t.Errorf("%s: %s is allowed only in %s", fset.Position(sel.Pos()), call, want)
				}
				return true
			})
		}
	}
	if checked == 0 {
		t.Fatal("no source files scanned")
	}
}

// TestRealFilesystemNeverOpened runs the real OSStat against a home
// directory whose credentials file holds a sentinel and cannot be read.
// The FIFO variant, which would hang on open, is in fifo_unix_test.go.
func TestRealFilesystemNeverOpened(t *testing.T) {
	dir := t.TempDir()
	aws := filepath.Join(dir, ".aws")
	if err := os.MkdirAll(filepath.Join(aws, "sso", "cache"), 0o700); err != nil {
		t.Fatal(err)
	}
	creds := filepath.Join(aws, "credentials")
	if err := os.WriteFile(creds, []byte("[default]\naws_secret_access_key = "+sentinel+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(creds, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(creds, 0o600) })

	r := Check(context.Background(), Options{Env: fakeEnv{}, Home: dir, Metadata: fakeProbe{}})
	if r.Result != GovernedPath {
		t.Fatalf("result = %q, want governed_path", r.Result)
	}
	if got := names(r.Found); !reflect.DeepEqual(got, []string{"~/.aws/credentials", "~/.aws/sso/cache"}) {
		t.Fatalf("found = %v", got)
	}
	assertNoSentinel(t, r)
}

// TestOSEnvNeverLeaksValues sets real variables to the sentinel.
func TestOSEnvNeverLeaksValues(t *testing.T) {
	t.Setenv("AWS_SECRET_ACCESS_KEY", sentinel)
	t.Setenv("TF_TOKEN_app_terraform_io", sentinel)
	t.Setenv("AWS_SESSION_TOKEN", "")
	r := Check(context.Background(), Options{Env: OSEnv{}, FS: &statOnlyFS{}, Home: home, Metadata: fakeProbe{}})
	got := map[string]bool{}
	for _, f := range r.Found {
		got[f.Name] = true
	}
	if !got["AWS_SECRET_ACCESS_KEY"] || !got["TF_TOKEN_app_terraform_io"] {
		t.Fatalf("found = %v, want both sentinel variables", names(r.Found))
	}
	if got["AWS_SESSION_TOKEN"] {
		t.Error("an empty variable was reported as set")
	}
	for _, n := range (OSEnv{}).Names() {
		if strings.Contains(n, sentinel) || strings.Contains(n, "=") {
			t.Fatalf("Names returned more than a name: %q", n)
		}
	}
	assertNoSentinel(t, r)
}

func TestJSONShape(t *testing.T) {
	r := Check(context.Background(), Options{
		Env: fakeEnv{"AWS_PROFILE": "x"}, FS: &statOnlyFS{}, Home: home, Metadata: fakeProbe{},
		Identity: true, Runner: fakeRunner{out: identityJSON},
	})
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	want := []string{"found", "identity", "result", "unchecked"}
	if !sameSet(keys, want) {
		t.Fatalf("top-level keys = %v, want %v", keys, want)
	}
	if got["result"] != "governed_path" {
		t.Errorf("result = %v", got["result"])
	}
	id, _ := got["identity"].(map[string]any)
	if len(id) != 2 || id["account"] != "123456789012" || id["arn"] != "arn:aws:iam::123456789012:user/dev" {
		t.Errorf("identity = %v", id)
	}
	// A clean run still has the arrays, never null.
	clean, err := json.Marshal(Check(context.Background(), Options{Env: fakeEnv{}, FS: &statOnlyFS{}, Home: home, Metadata: fakeProbe{}}))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"result":"keyless","found":[],"unchecked":[]}`; string(clean) != want {
		t.Errorf("clean JSON = %s, want %s", clean, want)
	}
}

func TestRenderText(t *testing.T) {
	cases := []struct {
		name string
		r    Report
		want []string
	}{
		{"keyless", Report{Result: Keyless}, []string{"edict preflight: none found\n", "None found: preflight found no cloud credentials", "opened no credential"}},
		{"governed", Report{Result: GovernedPath, Found: []Finding{{SourceFile, "~/.aws/credentials", "AWS shared credentials file (exists; not opened)"}}},
			[]string{"edict preflight: governed path\n", "Found on this machine:\n  - ~/.aws/credentials (file)", "act around it", "not a boundary"}},
		{"incomplete", Report{Result: Incomplete, Unchecked: []Unchecked{{SourceFile, "~/.aws/config", "stat failed: permission denied"}}},
			[]string{"edict preflight: incomplete\n", "Could not check:\n  - ~/.aws/config (file): stat failed", "a clean result is not confirmed"}},
		{"identity", Report{Result: Keyless, Identity: &Identity{"123456789012", "arn:aws:iam::123456789012:user/dev"}}, []string{"account 123456789012\n  arn:aws:iam::123456789012:user/dev\n"}},
		{"identity error", Report{Result: Keyless, IdentityError: "boom"}, []string{"Identity check failed: boom\n", "the aws CLI ran as it always does"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			if err := RenderText(&b, tc.r); err != nil {
				t.Fatal(err)
			}
			out := b.String()
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("output lacks %q:\n%s", w, out)
				}
			}
			if ran := tc.r.Identity != nil || tc.r.IdentityError != ""; ran != strings.Contains(out, "the aws CLI ran as it always does") {
				t.Errorf("identity note shown = %v, want %v", !ran, ran)
			}
			if strings.ContainsRune(out, '\u2014') {
				t.Error("output contains an em dash")
			}
			for _, line := range strings.Split(out, "\n") {
				if len([]rune(line)) > 80 {
					t.Errorf("line longer than 80: %q", line)
				}
			}
		})
	}
	if err := RenderText(failWriter{}, Report{Result: Keyless}); err == nil {
		t.Error("RenderText ignored a write error")
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func assertNoSentinel(t *testing.T, r Report) {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var text bytes.Buffer
	if err := RenderText(&text, r); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), sentinel) || strings.Contains(text.String(), sentinel) {
		t.Fatalf("a secret value reached the report:\n%s\n%s", b, text.String())
	}
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[string]int{}
	for _, x := range a {
		m[x]++
	}
	for _, x := range b {
		m[x]--
	}
	for _, v := range m {
		if v != 0 {
			return false
		}
	}
	return true
}
