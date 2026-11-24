package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// cliPackages are the only first-party directories edict may link or test
// against: the command and the CLI packages under internal/edictcli.
var cliPackages = []string{"cmd/edict", "internal/edictcli"}

// TestEdictLinksOnlyCLIPackages keeps the edict CLI self-contained: neither
// the binary nor its tests may link a package of this module outside
// cmd/edict and internal/edictcli. The CLI talks to the Edict server only
// over its public API; when the CLI needs a value the server owns, it keeps
// its own copy, and the server pins the two together with its own test.
//
// It checks every release target, since a file can be built on one GOOS or
// GOARCH only, and includes test imports (-test).
func TestEdictLinksOnlyCLIPackages(t *testing.T) {
	for _, target := range releaseTargets(t) {
		goos, goarch, _ := strings.Cut(target, "/")
		cmd := exec.Command("go", "list", "-deps", "-test",
			"-f", "{{if not .Standard}}{{.ImportPath}}{{end}}",
			modulePath+"/cmd/edict", modulePath+"/internal/edictcli/...")
		cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
		out, err := cmd.Output()
		if err != nil {
			var stderr string
			if exitErr := (*exec.ExitError)(nil); errors.As(err, &exitErr) {
				stderr = string(exitErr.Stderr)
			}
			t.Fatalf("go list -deps -test (%s): %v\n%s", target, err, stderr)
		}
		reported := map[string]bool{}
		for line := range strings.Lines(string(out)) {
			dir, ok := moduleDir(line)
			if !ok || isCLIPackage(dir) || reported[dir] {
				continue
			}
			reported[dir] = true
			t.Errorf("edict (%s) depends on %s/%s, which is outside cmd/edict and internal/edictcli. "+
				"keep the CLI self-contained: "+
				"copy the value the CLI needs into internal/edictcli",
				target, modulePath, dir)
		}
	}
}

// moduleDir returns the module-relative directory of one `go list -test`
// import path, or false for a package outside this module. With -test, go
// list also prints test variants: "p [p.test]" for a package recompiled
// for its tests, "p_test [p.test]" for an external test package and
// "p.test" for the generated test main. All of them are reduced to p.
func moduleDir(line string) (string, bool) {
	pkg, _, _ := strings.Cut(strings.TrimSpace(line), " ")
	dir, ok := strings.CutPrefix(pkg, modulePath+"/")
	if !ok {
		return "", false
	}
	dir = strings.TrimSuffix(dir, ".test")
	dir = strings.TrimSuffix(dir, "_test")
	return dir, true
}

func isCLIPackage(dir string) bool {
	for _, p := range cliPackages {
		if dir == p || strings.HasPrefix(dir, p+"/") {
			return true
		}
	}
	return false
}

func TestModuleDir(t *testing.T) {
	for _, tc := range []struct {
		line, dir string
		ok        bool
	}{
		{modulePath + "/internal/edictcli/hook\n", "internal/edictcli/hook", true},
		{modulePath + "/internal/edictcli/preflight [" + modulePath + "/internal/edictcli/preflight.test]", "internal/edictcli/preflight", true},
		{modulePath + "/internal/edictcli/preflight_test [" + modulePath + "/internal/edictcli/preflight.test]", "internal/edictcli/preflight", true},
		{modulePath + "/cmd/edict.test", "cmd/edict", true},
		{modulePath + "/internal/other", "internal/other", true},
		{"gopkg.in/yaml.v3", "", false},
		{"", "", false},
	} {
		dir, ok := moduleDir(tc.line)
		if dir != tc.dir || ok != tc.ok {
			t.Errorf("moduleDir(%q) = %q, %v; want %q, %v", tc.line, dir, ok, tc.dir, tc.ok)
		}
	}
	for _, tc := range []struct {
		dir  string
		want bool
	}{
		{"cmd/edict", true},
		{"internal/edictcli", true},
		{"internal/edictcli/hook", true},
		{"internal/edictclix", false},
		{"cmd/edictd", false},
		{"internal/other", false},
	} {
		if got := isCLIPackage(tc.dir); got != tc.want {
			t.Errorf("isCLIPackage(%q) = %v, want %v", tc.dir, got, tc.want)
		}
	}
}
