package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const modulePath = "github.com/edictlabs/edict-cli"

// releaseTargets returns the GOOS/GOARCH pairs scripts/edict-dist.sh builds,
// from its TARGETS=(...) line.
func releaseTargets(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "scripts", "edict-dist.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(raw)) {
		list, ok := strings.CutPrefix(strings.TrimSpace(line), "TARGETS=(")
		if !ok {
			continue
		}
		list, ok = strings.CutSuffix(list, ")")
		targets := strings.Fields(list)
		if !ok || len(targets) == 0 {
			t.Fatalf("edict-dist.sh TARGETS line %q is not a one-line bash array", line)
		}
		for _, target := range targets {
			if goos, goarch, ok := strings.Cut(target, "/"); !ok || goos == "" || goarch == "" {
				t.Fatalf("edict-dist.sh target %q is not GOOS/GOARCH", target)
			}
		}
		return targets
	}
	t.Fatal("edict-dist.sh has no TARGETS=(...) line; the recipe changed and this guard no longer covers it")
	return nil
}

// workflowStep is the part of a workflow step the guards read.
type workflowStep struct {
	Name string            `yaml:"name"`
	Uses string            `yaml:"uses"`
	Env  map[string]string `yaml:"env"`
	Run  string            `yaml:"run"`
}

// workflowJob is the part of a workflow job the guards read.
type workflowJob struct {
	If             string            `yaml:"if"`
	RunsOn         string            `yaml:"runs-on"`
	TimeoutMinutes int               `yaml:"timeout-minutes"`
	Permissions    map[string]string `yaml:"permissions"`
	Env            map[string]string `yaml:"env"`
	Steps          []workflowStep    `yaml:"steps"`
}

// workflow is the part of a workflow file the guards read.
type workflow struct {
	On          map[string]any    `yaml:"on"`
	Permissions map[string]string `yaml:"permissions"`
	Concurrency struct {
		CancelInProgress bool `yaml:"cancel-in-progress"`
	} `yaml:"concurrency"`
	Jobs map[string]workflowJob `yaml:"jobs"`
}

func readWorkflow(t *testing.T, name string) (workflow, string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", name))
	if err != nil {
		t.Fatal(err)
	}
	var wf workflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return wf, string(raw)
}

// TestReleasePublishesToThisRepo pins where and how edict is published: to
// this repository's own releases, on tag pushes only, by the publish job
// alone and with nothing but its own GITHUB_TOKEN, after checking the
// repository and tag, and after every file verified against the bundle
// with no credentials. Each job holds only the permissions it needs, and
// every job runs on a GitHub-hosted runner.
func TestReleasePublishesToThisRepo(t *testing.T) {
	wf, raw := readWorkflow(t, "release.yml")
	if wf.Concurrency.CancelInProgress {
		t.Error("release.yml cancels in-progress runs; a cancelled release can leave a half-made release")
	}
	if len(wf.Permissions) != 1 || wf.Permissions["contents"] != "read" {
		t.Errorf("workflow permissions = %v, want only contents: read", wf.Permissions)
	}
	if strings.Contains(raw, "secrets.") {
		t.Error("release.yml reads a secret; the release is published with the publish job's GITHUB_TOKEN only")
	}

	wantPerms := map[string]map[string]string{
		"version": {"contents": "read"},
		"build":   {"contents": "read"},
		"attest":  {"id-token": "write", "attestations": "write"},
		"publish": {"contents": "write"},
	}
	if got := slices.Sorted(maps.Keys(wf.Jobs)); !slices.Equal(got, slices.Sorted(maps.Keys(wantPerms))) {
		t.Errorf("release.yml jobs = %v, want %v", got, slices.Sorted(maps.Keys(wantPerms)))
	}
	for name, job := range wf.Jobs {
		if want, ok := wantPerms[name]; ok && !maps.Equal(job.Permissions, want) {
			t.Errorf("job %s permissions = %v, want exactly %v", name, job.Permissions, want)
		}
		if job.RunsOn != "ubuntu-latest" {
			t.Errorf("job %s runs on %q, want the GitHub-hosted ubuntu-latest", name, job.RunsOn)
		}
		if job.TimeoutMinutes <= 0 {
			t.Errorf("job %s sets no timeout-minutes", name)
		}
		for _, step := range job.Steps {
			if step.Uses != "" && !shaPinned(step.Uses) {
				t.Errorf("job %s uses %q, not pinned to a commit SHA", name, step.Uses)
			}
		}
	}

	// Only code already on main is released.
	onMain := false
	for _, step := range wf.Jobs["version"].Steps {
		if strings.Contains(step.Run, `git merge-base --is-ancestor "$GITHUB_SHA" origin/main`) {
			onMain = true
		}
	}
	if !onMain {
		t.Error("the version job does not check that the tagged commit is on main")
	}

	for _, name := range []string{"attest", "publish"} {
		if got := wf.Jobs[name].If; got != "${{ github.event_name == 'push' }}" {
			t.Errorf("%s runs if %q; it must run on tag pushes only, never on a dry run", name, got)
		}
	}

	// The attest job keeps exactly this run's bundle for publish to attach.
	staged := false
	for _, step := range wf.Jobs["attest"].Steps {
		if strings.Contains(step.Run, `grep -c . "$BUNDLE"`) && strings.Contains(step.Run, `if [ "$lines" != 1 ]`) &&
			strings.Contains(step.Run, "provenance/edict-provenance.sigstore.json") {
			staged = true
		}
	}
	if !staged {
		t.Error("the attest job does not check that its bundle file holds exactly one bundle before staging it")
	}

	pub := wf.Jobs["publish"]
	if len(pub.Steps) < 2 {
		t.Fatal("publish has too few steps")
	}
	const jobToken = "${{ github.token }}"
	first := pub.Steps[0]
	if first.Env["GH_TOKEN"] != jobToken {
		t.Errorf("publish's first step %q does not run the repository and release checks", first.Name)
	}
	for _, want := range []string{
		`"$name" != "$GITHUB_REPOSITORY"`,
		`"$archived" != "false"`,
		"select(.tag_name == env.TAG)",
	} {
		if !strings.Contains(first.Run, want) {
			t.Errorf("publish's first step lacks the check %q", want)
		}
	}
	if strings.Contains(first.Run, ".visibility") || strings.Contains(first.Run, "PRERELEASE") {
		t.Error("repository visibility and release type must not gate tag publication")
	}
	if !strings.Contains(pub.Steps[1].Run, `"$tagged" != "$GITHUB_SHA"`) {
		t.Errorf("publish's second step %q does not check that the tag still names the built commit", pub.Steps[1].Name)
	}

	// Every file is verified against the bundle the way a user checks it,
	// with no credentials, before the release is created.
	verifyAt, createAt, creates := -1, -1, 0
	for i, step := range pub.Steps {
		if tok, ok := step.Env["GH_TOKEN"]; ok && tok != jobToken {
			t.Errorf("publish step %q uses GH_TOKEN %q; only the job's GITHUB_TOKEN is allowed", step.Name, tok)
		}
		if strings.Contains(step.Run, "gh release create") {
			creates++
			if createAt < 0 {
				createAt = i
			}
			// The release is attached to the pushed tag and never creates one.
			for _, want := range []string{`--repo "$GITHUB_REPOSITORY"`, "--verify-tag", "dist/install-edict.sh", "dist/SHA256SUMS", "provenance/edict-provenance.sigstore.json"} {
				if !strings.Contains(step.Run, want) {
					t.Errorf("gh release create in %q lacks %q", step.Name, want)
				}
			}
			if strings.Contains(step.Run, "git/refs") {
				t.Errorf("publish step %q creates a ref; the release must attach to the pushed tag only", step.Name)
			}
		}
		// The release notes show the command too; the check is the step
		// that runs it on the downloaded bundle.
		if !strings.Contains(step.Run, "gh attestation verify") || !strings.Contains(step.Run, "../provenance/") {
			continue
		}
		if verifyAt >= 0 {
			t.Errorf("publish has more than one bundle verification step")
		}
		verifyAt = i
		if _, ok := step.Env["GH_TOKEN"]; ok {
			t.Errorf("publish step %q verifies with a GH_TOKEN; the check must run without credentials", step.Name)
		}
		for _, want := range []string{
			"unset GH_TOKEN GITHUB_TOKEN",
			`GH_CONFIG_DIR="$(mktemp -d)"`,
			`signer="${GITHUB_REPOSITORY}/.github/workflows/release.yml"`,
			"--bundle ../provenance/edict-provenance.sigstore.json",
			"gh attestation verify \"$file\"",
			`--repo "$GITHUB_REPOSITORY"`,
			`--signer-workflow "$signer"`,
			`--source-ref "refs/tags/$TAG"`,
			"--deny-self-hosted-runners",
			"< SHA256SUMS",
		} {
			if !strings.Contains(step.Run, want) {
				t.Errorf("publish step %q lacks %q in its credential-less verification", step.Name, want)
			}
		}
	}
	if creates != 1 {
		t.Errorf("publish has %d gh release create steps, want exactly 1", creates)
	}
	if verifyAt < 0 || createAt < 0 || verifyAt > createAt {
		t.Errorf("publish verifies against the bundle at step %d and creates the release at step %d; verification must come first", verifyAt, createAt)
	}
}

// TestCIRunsVetTestAndDist keeps ci.yml running go vet, go test and a
// cross-compile of every release target on pushes to main and on pull
// requests, read-only.
func TestCIRunsVetTestAndDist(t *testing.T) {
	wf, raw := readWorkflow(t, "ci.yml")
	if _, ok := wf.On["pull_request"]; !ok {
		t.Error("ci.yml does not run on pull_request")
	}
	if _, ok := wf.On["push"]; !ok {
		t.Error("ci.yml does not run on push")
	}
	if strings.Contains(raw, "pull_request_target") {
		t.Error("ci.yml uses pull_request_target; fork pull requests must not run with this repository's token")
	}
	if len(wf.Permissions) != 1 || wf.Permissions["contents"] != "read" {
		t.Errorf("ci.yml permissions = %v, want only contents: read", wf.Permissions)
	}
	var runs []string
	for name, job := range wf.Jobs {
		if len(job.Permissions) != 1 || job.Permissions["contents"] != "read" {
			t.Errorf("ci.yml job %s permissions = %v, want only contents: read", name, job.Permissions)
		}
		for _, step := range job.Steps {
			if step.Uses != "" && !shaPinned(step.Uses) {
				t.Errorf("ci.yml job %s uses %q, not pinned to a commit SHA", name, step.Uses)
			}
			runs = append(runs, step.Run)
		}
	}
	for _, want := range []string{"go vet ./...", "go test ./...", "scripts/edict-dist.sh"} {
		if !slices.ContainsFunc(runs, func(r string) bool { return strings.Contains(r, want) }) {
			t.Errorf("ci.yml runs no step with %q", want)
		}
	}
}

// shaPinned reports whether a uses: reference names a full commit SHA.
func shaPinned(uses string) bool {
	_, ref, ok := strings.Cut(uses, "@")
	if !ok || len(ref) != 40 {
		return false
	}
	for _, c := range ref {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}
