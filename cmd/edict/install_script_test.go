package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The installer, scripts/install-edict.sh, is run against a fake gh
// that serves a release from a directory, so every refusal is exercised
// without the network: the script must install only an archive whose
// checksum, provenance and reported version all check out.

const installTestVersion = "1.2.0"

// provenanceBundle is the signed provenance bundle every release carries,
// attached by release.yml's publish job.
const provenanceBundle = "edict-provenance.sigstore.json"

// fakeGH stands in for gh: auth status passes, release list prints
// $FAKE_LATEST_TAG (what the script's --jq filter would print: the newest
// edict tag, or nothing), release download copies the asked-for patterns of
// $FAKE_RELEASE_TAG out of $FAKE_RELEASE_DIR, and attestation verify passes
// only for a downloaded copy of this OS's archive, checked against a
// downloaded bundle (--bundle) identical to $FAKE_SIGNED_BUNDLE, the one the
// release workflow signed, and when $FAKE_ATTEST is "ok". Every call is
// logged to $FAKE_LOG.
const fakeGH = `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_LOG"
case "$1 $2" in
  "auth status") exit 0 ;;
  "release list") printf '%s\n' "$FAKE_LATEST_TAG"; exit 0 ;;
  "release download")
    tag="$3"
    shift 3
    dir=""
    pats=""
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --dir) dir="$2"; shift 2 ;;
        --pattern) pats="$pats $2"; shift 2 ;;
        *) shift ;;
      esac
    done
    if [ "$tag" != "$FAKE_RELEASE_TAG" ]; then
      echo "release not found" >&2
      exit 1
    fi
    for p in $pats; do
      if [ -f "$FAKE_RELEASE_DIR/$p" ]; then cp "$FAKE_RELEASE_DIR/$p" "$dir/"; fi
    done
    exit 0
    ;;
  "attestation verify")
    # Only the downloaded archive for this OS, byte-identical to the one
    # the release holds, has provenance; anything else fails as it would.
    file="$3"
    bundle=""
    shift 3
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --bundle) bundle="$2"; shift 2 ;;
        *) shift ;;
      esac
    done
    # Without --bundle, gh would ask the attestation API online; the
    # installer must check offline, against the release's own bundle.
    if [ -z "$bundle" ]; then
      echo "verification failed: the installer must verify against --bundle" >&2
      exit 1
    fi
    if ! cmp -s "$bundle" "$FAKE_SIGNED_BUNDLE"; then
      echo "verification failed: $bundle is not the signed provenance bundle" >&2
      exit 1
    fi
    case "$(basename "$file")" in
      edict_*_"$FAKE_OS"_amd64.tar.gz | edict_*_"$FAKE_OS"_arm64.tar.gz) ;;
      *) echo "verification failed: no attestation for $file" >&2; exit 1 ;;
    esac
    if ! cmp -s "$file" "$FAKE_RELEASE_DIR/$(basename "$file")"; then
      echo "verification failed: $file is not the released archive" >&2
      exit 1
    fi
    if [ "$FAKE_ATTEST" = ok ]; then exit 0; fi
    echo "verification failed: no matching attestation" >&2
    exit 1
    ;;
esac
echo "fake gh: unexpected call: $*" >&2
exit 2
`

type installFixture struct {
	t          *testing.T
	releaseDir string
	installDir string
	binDir     string
	log        string
	realTar    string
	tarLog     string
	ranMarker  string
	signed     string
	latestTag  string
	attest     string
	binary     []byte
}

// fakeEdict is an edict that reports version and, when $EDICT_RAN_MARKER is
// set, creates that file, so a test can tell whether the installer ran it.
func fakeEdict(version string) []byte {
	return fmt.Appendf(nil, "#!/bin/sh\nif [ -n \"${EDICT_RAN_MARKER:-}\" ]; then : > \"$EDICT_RAN_MARKER\"; fi\necho 'edict %s (commit 0123456789ab, built 2026-11-10T00:00:00Z)'\n", version)
}

// tarEntry is one member of a test archive: a regular file with body, or a
// symlink to link when link is set.
type tarEntry struct {
	name string
	body []byte
	link string
}

func tarGz(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	return tarGzEntries(t, tarEntry{name: name, body: content})
}

func tarGzEntries(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o755, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		if e.link != "" {
			hdr = &tar.Header{Name: e.name, Mode: 0o777, Linkname: e.link, Typeflag: tar.TypeSymlink}
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if e.link == "" {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func hostOS(t *testing.T) string {
	t.Helper()
	switch runtime.GOOS {
	case "darwin", "linux":
		return runtime.GOOS
	default:
		t.Skipf("install-edict.sh supports darwin and linux, not %s", runtime.GOOS)
		return ""
	}
}

// newInstallFixture builds a release of edict 1.2.0 for this OS, both
// architectures (the script picks one from uname), with a matching
// SHA256SUMS that also lists install-edict.sh, as a real release does.
func newInstallFixture(t *testing.T) *installFixture {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not available")
	}
	hostOS(t) // skips on an OS the installer does not support
	root := t.TempDir()
	f := &installFixture{
		t:          t,
		releaseDir: filepath.Join(root, "release"),
		installDir: filepath.Join(root, "install"),
		binDir:     filepath.Join(root, "bin"),
		log:        filepath.Join(root, "gh.log"),
		tarLog:     filepath.Join(root, "tar.log"),
		ranMarker:  filepath.Join(root, "edict-ran"),
		signed:     filepath.Join(root, "signed-bundle.json"),
		latestTag:  "edict-v" + installTestVersion,
		attest:     "ok",
		binary:     fakeEdict(installTestVersion),
	}
	for _, d := range []string{f.releaseDir, f.binDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(f.binDir, "gh"), []byte(fakeGH), 0o755); err != nil {
		t.Fatal(err)
	}
	realTar, err := exec.LookPath("tar")
	if err != nil {
		t.Skip("tar is not available")
	}
	f.realTar = realTar
	if err := os.WriteFile(filepath.Join(f.binDir, "tar"), []byte(tarSpy), 0o755); err != nil {
		t.Fatal(err)
	}
	signed := []byte(`{"mediaType":"application/vnd.dev.sigstore.bundle.v0.3+json"}` + "\n")
	if err := os.WriteFile(f.signed, signed, 0o644); err != nil {
		t.Fatal(err)
	}
	f.write(provenanceBundle, signed)
	f.publish(tarGz(t, "edict", f.binary))
	return f
}

// publish writes data as both archives and a SHA256SUMS that matches them,
// listing install-edict.sh too.
func (f *installFixture) publish(data []byte) {
	f.t.Helper()
	installer, err := os.ReadFile(filepath.Join("..", "..", "scripts", "install-edict.sh"))
	if err != nil {
		f.t.Fatal(err)
	}
	f.rewriteArchives(data)
	var sums strings.Builder
	sum := sha256.Sum256(data)
	for _, arch := range []string{"amd64", "arm64"} {
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(sum[:]), f.archive(hostOS(f.t), arch))
	}
	isum := sha256.Sum256(installer)
	fmt.Fprintf(&sums, "%s  install-edict.sh\n", hex.EncodeToString(isum[:]))
	f.write("SHA256SUMS", []byte(sums.String()))
}

func (f *installFixture) archive(osName, arch string) string {
	return fmt.Sprintf("edict_%s_%s_%s.tar.gz", installTestVersion, osName, arch)
}

func (f *installFixture) write(name string, data []byte) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.releaseDir, name), data, 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// rewriteArchives replaces both archives' contents, leaving SHA256SUMS as it
// was.
func (f *installFixture) rewriteArchives(data []byte) {
	f.t.Helper()
	osName := hostOS(f.t)
	for _, arch := range []string{"amd64", "arm64"} {
		f.write(f.archive(osName, arch), data)
	}
}

func (f *installFixture) run(args ...string) (string, error) {
	f.t.Helper()
	cmd := exec.Command("sh", append([]string{filepath.Join("..", "..", "scripts", "install-edict.sh")}, args...)...)
	cmd.Env = f.env(f.t.TempDir())
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// env is the installer's environment: the fake gh first on PATH and tmpdir
// as TMPDIR.
func (f *installFixture) env(tmpdir string) []string {
	return append(os.Environ(),
		"PATH="+f.binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"EDICT_INSTALL_DIR="+f.installDir,
		"TMPDIR="+tmpdir,
		"FAKE_LOG="+f.log,
		"FAKE_RELEASE_DIR="+f.releaseDir,
		"FAKE_RELEASE_TAG=edict-v"+installTestVersion,
		"FAKE_LATEST_TAG="+f.latestTag,
		"FAKE_ATTEST="+f.attest,
		"FAKE_SIGNED_BUNDLE="+f.signed,
		"FAKE_OS="+runtime.GOOS,
		"REAL_TAR="+f.realTar,
		"TAR_SPY_LOG="+f.tarLog,
		"EDICT_RAN_MARKER="+f.ranMarker,
	)
}

func (f *installFixture) ghCalls() string {
	f.t.Helper()
	raw, err := os.ReadFile(f.log)
	if err != nil && !os.IsNotExist(err) {
		f.t.Fatal(err)
	}
	return string(raw)
}

func (f *installFixture) assertNotInstalled() {
	f.t.Helper()
	if _, err := os.Stat(filepath.Join(f.installDir, "edict")); !os.IsNotExist(err) {
		f.t.Errorf("edict was installed (stat err %v); the installer must refuse", err)
	}
	// A refusal leaves nothing in the install dir, staged copies included.
	entries, err := os.ReadDir(f.installDir)
	if err != nil && !os.IsNotExist(err) {
		f.t.Fatal(err)
	}
	if len(entries) != 0 {
		f.t.Errorf("a refused install left %v in the install dir", entryNames(entries))
	}
}

// olderVersion is the edict a test installs before running the installer,
// standing in for the release a developer already has.
const olderVersion = "1.1.0"

// seedOlder installs an older edict where the installer will put the new
// one and returns its bytes.
func (f *installFixture) seedOlder() []byte {
	f.t.Helper()
	older := fakeEdict(olderVersion)
	if err := os.MkdirAll(f.installDir, 0o755); err != nil {
		f.t.Fatal(err)
	}
	path := filepath.Join(f.installDir, "edict")
	if err := os.WriteFile(path, older, 0o755); err != nil {
		f.t.Fatal(err)
	}
	// WriteFile's mode is subject to the umask; the seeded edict must be
	// exactly 0755 for the check after the run to mean anything.
	if err := os.Chmod(path, 0o755); err != nil {
		f.t.Fatal(err)
	}
	return older
}

// assertOlderKept checks that a refused install left the seeded edict as it
// was: the same bytes, still a regular 0755 file that runs and reports the
// older version, and the only entry in the install dir, so no staged copy
// of the refused download was left behind next to it.
func (f *installFixture) assertOlderKept(older []byte) {
	f.t.Helper()
	path := filepath.Join(f.installDir, "edict")
	got, err := os.ReadFile(path)
	if err != nil {
		f.t.Errorf("the older edict is gone after a refused install: %v", err)
		return
	}
	if !bytes.Equal(got, older) {
		f.t.Errorf("a refused install changed the older edict")
	}
	info, err := os.Lstat(path)
	if err != nil {
		f.t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o755 {
		f.t.Errorf("the older edict is mode %v after a refused install, want a regular 0755 file", info.Mode())
	}
	out, err := exec.Command(path, "version").Output()
	if err != nil {
		f.t.Errorf("the older edict no longer runs after a refused install: %v", err)
	} else if !strings.HasPrefix(string(out), "edict "+olderVersion+" (") {
		f.t.Errorf("the older edict reports %q after a refused install, want edict %s", out, olderVersion)
	}
	entries, err := os.ReadDir(f.installDir)
	if err != nil {
		f.t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "edict" {
		f.t.Errorf("install dir holds %v after a refused install, want only the older edict", entryNames(entries))
	}
}

func entryNames(entries []os.DirEntry) []string {
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestInstallScriptInstallsVerifiedLatest(t *testing.T) {
	f := newInstallFixture(t)
	out, err := f.run()
	if err != nil {
		t.Fatalf("install failed: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(f.installDir, "edict"))
	if err != nil {
		t.Fatalf("edict not installed: %v\n%s", err, out)
	}
	if !bytes.Equal(got, f.binary) {
		t.Errorf("installed edict is not the release binary")
	}
	info, err := os.Stat(filepath.Join(f.installDir, "edict"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("installed mode %v, want 0755", info.Mode().Perm())
	}
	if !strings.Contains(out, "installed edict "+installTestVersion+" (") {
		t.Errorf("output does not report the installed version:\n%s", out)
	}

	calls := f.ghCalls()
	for _, want := range []string{
		"release list --repo edictlabs/edict-cli --exclude-drafts --exclude-pre-releases",
		`select(startswith("edict-v"))`,
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("the newest edict release was not looked up with %q:\n%s", want, calls)
		}
	}
	var verify string
	for line := range strings.Lines(calls) {
		if strings.HasPrefix(line, "attestation verify ") {
			verify = line
		}
	}
	// The verified file is the downloaded archive in the installer's
	// temporary directory, not the installer or anything in the install dir.
	file := strings.Fields(verify)
	if len(file) < 3 || !strings.Contains(file[2], "edict-install.") ||
		!strings.HasPrefix(filepath.Base(file[2]), "edict_"+installTestVersion+"_"+runtime.GOOS+"_") ||
		!strings.HasSuffix(file[2], ".tar.gz") {
		t.Errorf("attestation verify checked %q, want the downloaded %s archive", verify, runtime.GOOS)
	}
	for line := range strings.Lines(calls) {
		if strings.HasPrefix(line, "release download ") {
			for _, want := range []string{"--repo edictlabs/edict-cli", "--pattern " + provenanceBundle} {
				if !strings.Contains(line, want) {
					t.Errorf("release download call %q lacks %q", line, want)
				}
			}
		}
	}
	// The bundle checked against is the one downloaded with the archive.
	if fields := strings.Fields(verify); !slices.ContainsFunc(fields, func(a string) bool {
		return strings.Contains(a, "edict-install.") && filepath.Base(a) == provenanceBundle
	}) {
		t.Errorf("attestation verify call %q does not check the downloaded %s", verify, provenanceBundle)
	}
	for _, want := range []string{
		"--bundle ",
		"--repo edictlabs/edict-cli",
		"--signer-workflow edictlabs/edict-cli/.github/workflows/release.yml",
		"--source-ref refs/tags/edict-v" + installTestVersion,
		"--deny-self-hosted-runners",
	} {
		if !strings.Contains(verify, want) {
			t.Errorf("attestation verify call %q lacks %q", verify, want)
		}
	}
}

func TestInstallScriptExplicitVersionReplacesExisting(t *testing.T) {
	f := newInstallFixture(t)
	if err := os.MkdirAll(f.installDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.installDir, "edict"), fakeEdict(olderVersion), 0o755); err != nil {
		t.Fatal(err)
	}
	f.latestTag = "should-not-be-read"
	out, err := f.run("--version", installTestVersion)
	if err != nil {
		t.Fatalf("install failed: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(f.installDir, "edict"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, f.binary) {
		t.Errorf("the older edict was not replaced")
	}
	if strings.Contains(f.ghCalls(), "release list") {
		t.Errorf("--version still looked up the latest release")
	}
	entries, err := os.ReadDir(f.installDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("install dir holds %d entries, want only edict (no staged leftovers)", len(entries))
	}
}

// tarSpy wraps the real tar: after an extraction with -C, it records every
// path in the extract directory and its parent (the installer's temporary
// directory) before the installer's exit trap removes them.
const tarSpy = `#!/bin/sh
"$REAL_TAR" "$@"
status=$?
if [ "$1" = -xzf ] && [ "$3" = -C ]; then
  (cd "$4/.." && find . -mindepth 1) >> "$TAR_SPY_LOG"
fi
exit "$status"
`

// TestInstallScriptExtractsOnlyEdict gives the installer an archive that
// also holds a path-traversal member and an extra file: only edict is
// extracted and installed. A tar wrapper records what the extraction wrote
// inside the installer's temporary directory before it is cleaned up.
func TestInstallScriptExtractsOnlyEdict(t *testing.T) {
	f := newInstallFixture(t)
	f.publish(tarGzEntries(t,
		tarEntry{name: "../escaped", body: []byte("planted")},
		tarEntry{name: "extra", body: []byte("extra")},
		tarEntry{name: "edict", body: f.binary},
	))
	work := t.TempDir()
	tmp := filepath.Join(work, "tmp")
	if err := os.Mkdir(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", filepath.Join("..", "..", "scripts", "install-edict.sh"))
	cmd.Env = f.env(tmp)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("install failed: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(f.tarLog)
	if err != nil {
		t.Fatalf("the tar wrapper recorded nothing; the installer did not extract with -xzf ARCHIVE -C DIR: %v", err)
	}
	var extracted []string
	for line := range strings.Lines(string(raw)) {
		path := strings.TrimSpace(line)
		// The download and the extract directory itself are expected.
		if path == "./x" || path == "./SHA256SUMS" || path == "./"+provenanceBundle || strings.HasSuffix(path, ".tar.gz") {
			continue
		}
		extracted = append(extracted, path)
	}
	if len(extracted) != 1 || extracted[0] != "./x/edict" {
		t.Errorf("the installer's temporary directory held %v after extraction, want only ./x/edict", extracted)
	}
	entries, err := os.ReadDir(f.installDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "edict" {
		t.Errorf("install dir holds %v, want only edict", entries)
	}
	for _, dir := range []string{work, tmp} {
		if _, err := os.Stat(filepath.Join(dir, "escaped")); !os.IsNotExist(err) {
			t.Errorf("a traversal member was extracted into %s (stat err %v)", dir, err)
		}
	}
}

func TestInstallScriptHelpPrintsWholeHeader(t *testing.T) {
	f := newInstallFixture(t)
	out, err := f.run("--help")
	if err != nil {
		t.Fatalf("--help failed: %v\n%s", err, out)
	}
	for _, want := range []string{"Install the edict developer CLI", "Usage:", "--deny-self-hosted-runners", "Requires: gh"} {
		if !strings.Contains(out, want) {
			t.Errorf("--help lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "set -eu") || strings.Contains(out, "#!/bin/sh") {
		t.Errorf("--help printed code, not just the header:\n%s", out)
	}
	if calls := f.ghCalls(); calls != "" {
		t.Errorf("--help called gh:\n%s", calls)
	}
}

func TestInstallScriptRefuses(t *testing.T) {
	tests := []struct {
		name  string
		setup func(f *installFixture)
		args  []string
		want  string
		// attested is whether gh attestation verify should have been reached.
		attested bool
		// extracted is whether the archive should have been extracted, which
		// happens only after its checksum and provenance passed.
		extracted bool
	}{
		{
			name:  "checksum mismatch",
			setup: func(f *installFixture) { f.rewriteArchives(tarGz(f.t, "edict", fakeEdict("9.9.9"))) },
			want:  "checksum mismatch",
		},
		{
			name: "archive missing from SHA256SUMS",
			setup: func(f *installFixture) {
				f.write("SHA256SUMS", []byte(strings.Repeat("0", 64)+"  edict_1.2.0_other_amd64.tar.gz\n"))
			},
			want: "does not list",
		},
		{
			name: "archive listed twice",
			setup: func(f *installFixture) {
				raw, err := os.ReadFile(filepath.Join(f.releaseDir, "SHA256SUMS"))
				if err != nil {
					f.t.Fatal(err)
				}
				f.write("SHA256SUMS", append(raw, raw...))
			},
			want: "2 times",
		},
		{
			name: "malformed digest",
			setup: func(f *installFixture) {
				osName := hostOS(f.t)
				var sums strings.Builder
				for _, arch := range []string{"amd64", "arm64"} {
					fmt.Fprintf(&sums, "%s  %s\n", strings.Repeat("Z", 64), f.archive(osName, arch))
				}
				f.write("SHA256SUMS", []byte(sums.String()))
			},
			want: "malformed digest",
		},
		{
			name: "SHA256SUMS missing",
			setup: func(f *installFixture) {
				if err := os.Remove(filepath.Join(f.releaseDir, "SHA256SUMS")); err != nil {
					f.t.Fatal(err)
				}
			},
			want: "has no SHA256SUMS",
		},
		{
			name: "provenance bundle missing",
			setup: func(f *installFixture) {
				if err := os.Remove(filepath.Join(f.releaseDir, provenanceBundle)); err != nil {
					f.t.Fatal(err)
				}
			},
			want: "has no " + provenanceBundle,
		},
		{
			name:     "provenance bundle is not the release's",
			setup:    func(f *installFixture) { f.write(provenanceBundle, []byte("{}\n")) },
			want:     "did not verify",
			attested: true,
		},
		{
			name:     "provenance does not verify",
			setup:    func(f *installFixture) { f.attest = "fail" },
			want:     "did not verify",
			attested: true,
		},
		{
			name:  "no edict release",
			setup: func(f *installFixture) { f.latestTag = "" },
			want:  "no edict release among the newest 1000 releases",
		},
		{
			name:  "version not semver",
			setup: func(*installFixture) {},
			args:  []string{"--version", "1.2"},
			want:  "is not a version",
		},
		{
			name:  "version with shell characters",
			setup: func(*installFixture) {},
			args:  []string{"--version", "1.2.0;id"},
			want:  "is not a version",
		},
		{
			name:  "unknown argument",
			setup: func(*installFixture) {},
			args:  []string{"--yes"},
			want:  "unknown argument",
		},
		{
			name:      "binary reports another version",
			setup:     func(f *installFixture) { f.publish(tarGz(f.t, "edict", fakeEdict("1.1.0"))) },
			want:      "not edict " + installTestVersion,
			attested:  true,
			extracted: true,
		},
		{
			name: "edict is a symlink",
			setup: func(f *installFixture) {
				f.publish(tarGzEntries(f.t, tarEntry{name: "edict", link: "/bin/sh"}))
			},
			want:      "does not hold a regular edict binary",
			attested:  true,
			extracted: true,
		},
		{
			name: "archive without edict",
			setup: func(f *installFixture) {
				f.publish(tarGzEntries(f.t, tarEntry{name: "other", body: fakeEdict(installTestVersion)}))
			},
			want:      "could not extract edict",
			attested:  true,
			extracted: true,
		},
	}
	// Every refusal runs twice: into an empty install dir, where nothing may
	// appear, and over an older edict, which must survive untouched.
	for _, tt := range tests {
		for _, withOlder := range []bool{false, true} {
			name := tt.name + "/empty install dir"
			if withOlder {
				name = tt.name + "/older edict installed"
			}
			t.Run(name, func(t *testing.T) {
				f := newInstallFixture(t)
				var older []byte
				if withOlder {
					older = f.seedOlder()
				}
				tt.setup(f)
				out, err := f.run(tt.args...)
				if err == nil {
					t.Fatalf("installer succeeded, want refusal containing %q:\n%s", tt.want, out)
				}
				if !strings.Contains(out, tt.want) {
					t.Errorf("output lacks %q:\n%s", tt.want, out)
				}
				if withOlder {
					f.assertOlderKept(older)
				} else {
					f.assertNotInstalled()
				}
				if got := strings.Contains(f.ghCalls(), "attestation verify"); got != tt.attested {
					t.Errorf("attestation verify reached = %v, want %v", got, tt.attested)
				}
				// Nothing from an archive that failed its checksum or
				// provenance is extracted, let alone run.
				_, statErr := os.Stat(f.tarLog)
				if got := statErr == nil; got != tt.extracted {
					t.Errorf("archive extracted = %v, want %v", got, tt.extracted)
				}
				if !tt.extracted {
					if _, err := os.Stat(f.ranMarker); !os.IsNotExist(err) {
						t.Errorf("the downloaded edict was run before it was verified (stat err %v)", err)
					}
				}
			})
		}
	}
}

// chmodSpy wraps the real chmod and fails it on the installer's staged copy
// in the install dir, after that copy has been written, recording the
// staged path to $CHMOD_SPY_LOG. Every other chmod passes through.
const chmodSpy = `#!/bin/sh
for a in "$@"; do
  case "$(basename -- "$a")" in
    .edict.install.*)
      printf '%s\n' "$a" >> "$CHMOD_SPY_LOG"
      echo "chmod: $a: Operation not permitted" >&2
      exit 1
      ;;
  esac
done
exec "$REAL_CHMOD" "$@"
`

// TestInstallScriptFailedStagingKeepsOlderEdict fails the install at its
// last step, after a fully verified edict was copied to a staging file next
// to the older one: the older edict stays byte-identical and runnable, and
// the staging file is removed.
func TestInstallScriptFailedStagingKeepsOlderEdict(t *testing.T) {
	f := newInstallFixture(t)
	older := f.seedOlder()
	realChmod, err := exec.LookPath("chmod")
	if err != nil {
		t.Skip("chmod is not available")
	}
	if err := os.WriteFile(filepath.Join(f.binDir, "chmod"), []byte(chmodSpy), 0o755); err != nil {
		t.Fatal(err)
	}
	spyLog := filepath.Join(t.TempDir(), "chmod.log")
	cmd := exec.Command("sh", filepath.Join("..", "..", "scripts", "install-edict.sh"))
	cmd.Env = append(f.env(t.TempDir()), "REAL_CHMOD="+realChmod, "CHMOD_SPY_LOG="+spyLog)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("installer succeeded, want a refusal when the staged copy cannot be made executable:\n%s", out)
	}
	if !strings.Contains(string(out), "could not make") {
		t.Errorf("output lacks the staging failure:\n%s", out)
	}
	raw, err := os.ReadFile(spyLog)
	if err != nil {
		t.Fatalf("the installer never staged a copy in the install dir, so this test did not reach its last step: %v\n%s", err, out)
	}
	for line := range strings.Lines(string(raw)) {
		staged := strings.TrimSpace(line)
		if filepath.Dir(staged) != f.installDir {
			t.Errorf("staged copy %s is not in the install dir %s", staged, f.installDir)
		}
		if _, err := os.Lstat(staged); !os.IsNotExist(err) {
			t.Errorf("staged copy %s was left behind (stat err %v)", staged, err)
		}
	}
	f.assertOlderKept(older)
}

// installerVerify is how a developer checks the installer before running
// it: the same identity check the installer runs on the archive, signed by
// release.yml for the release's tag on a GitHub-hosted runner. The
// script's header and the release notes show it.
const installerVerify = `gh attestation verify install-edict.sh --bundle edict-provenance.sigstore.json --repo edictlabs/edict-cli --signer-workflow edictlabs/edict-cli/.github/workflows/release.yml --source-ref "refs/tags/$tag" --deny-self-hosted-runners`

// TestInstallScriptShipsWithRelease keeps the installer in the release: the
// recipe lists it in SHA256SUMS (which the attest job signs), the build
// uploads it, and the publish job attaches it. It also keeps the documented
// check of the installer identical everywhere it is shown.
func TestInstallScriptShipsWithRelease(t *testing.T) {
	for file, wants := range map[string][]string{
		"scripts/edict-dist.sh": {`install-edict.sh >SHA256SUMS`},
		".github/workflows/release.yml": {
			"run: scripts/edict-dist.sh",
			"dist/install-edict.sh\n",
			"dist/install-edict.sh dist/SHA256SUMS provenance/" + provenanceBundle,
			"subject-checksums: dist/SHA256SUMS",
			"cp \"$BUNDLE\" provenance/" + provenanceBundle,
			strings.NewReplacer("edictlabs/edict-cli", "${GITHUB_REPOSITORY}", "$tag", `\$tag`).Replace(installerVerify),
		},
		"scripts/install-edict.sh": {"#   " + installerVerify + "\n"},
	} {
		raw, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(file)))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(raw), want) {
				t.Errorf("%s lacks %q; the installer must ship, checksummed and attested, in every release", file, want)
			}
		}
	}
}
