#!/bin/sh
# Install the edict developer CLI from the GitHub releases of
# edictlabs/edict-cli, verified before anything is installed.
#
# edict is built, its provenance signed and its release published by
# .github/workflows/release.yml in edictlabs/edict-cli, from the source in
# that repository. Each release carries the signed provenance bundle,
# edict-provenance.sigstore.json, so the check runs against that file,
# offline.
#
# The installer ships in every edict release, next to the archives, and is
# listed in that release's SHA256SUMS, so it carries the same build
# provenance as the binaries. Check it before running it, with the same
# check it runs on the archive: signed by release.yml for the
# release's tag, on a GitHub-hosted runner. In one shell session:
#
#   tag="$(gh release list --repo edictlabs/edict-cli --exclude-drafts --exclude-pre-releases --limit 1000 --json tagName --jq '[.[].tagName | select(startswith("edict-v"))][0] // error("no edict release found")')"
#   gh release download "$tag" --repo edictlabs/edict-cli --pattern install-edict.sh --pattern edict-provenance.sigstore.json --clobber
#   gh attestation verify install-edict.sh --bundle edict-provenance.sigstore.json --repo edictlabs/edict-cli --signer-workflow edictlabs/edict-cli/.github/workflows/release.yml --source-ref "refs/tags/$tag" --deny-self-hosted-runners
#   sh install-edict.sh --version "${tag#edict-v}"
#
# Usage:
#   sh install-edict.sh [--version X.Y.Z] [--dir DIR]
#
#   --version   the edict release to install, for example 1.2.0 or
#               1.2.0-rc.1. Default: the newest edict-v* release that is
#               not a draft or prerelease. Other releases in the repository
#               are skipped.
#   --dir       where to put the edict binary. Default $EDICT_INSTALL_DIR,
#               else $HOME/.local/bin. Never needs root: pick a directory
#               you own.
#
# What it does, refusing at the first check that fails:
#   1. downloads edict_<version>_<os>_<arch>.tar.gz, SHA256SUMS and
#      edict-provenance.sigstore.json from the release with gh;
#   2. checks the archive's SHA-256 against its one line in SHA256SUMS;
#   3. checks the archive's build provenance against that bundle with gh
#      attestation verify: it must be signed by
#      .github/workflows/release.yml in edictlabs/edict-cli, for this
#      release's tag, on a GitHub-hosted runner;
#   4. extracts only the edict binary and checks it reports the version
#      asked for;
#   5. moves it into place, replacing an older edict there in one rename.
#
# macOS and Linux, amd64 and arm64. On Windows, download the zip from the
# release and check it with gh attestation verify by hand.
#
# Requires: gh (signed in to any GitHub account; the provenance check
# itself needs no sign-in), tar, gzip, uname, awk, grep, mktemp, and
# sha256sum or shasum.
set -eu

# REPO holds the source, builds and signs the releases, and serves them.
REPO=edictlabs/edict-cli
SIGNER_WORKFLOW="$REPO/.github/workflows/release.yml"
BUNDLE=edict-provenance.sigstore.json

die() {
  printf 'install-edict: %s\n' "$*" >&2
  exit 1
}

say() {
  printf 'install-edict: %s\n' "$*"
}

# is_semver VALUE: VALUE is semver with an optional prerelease and no build
# metadata, the form edict-dist.sh and release.yml accept. The
# character check comes first so no newline or shell metacharacter reaches
# the line-based grep.
is_semver() {
  case "$1" in
    "" | *[!0-9A-Za-z.-]*) return 1 ;;
  esac
  printf '%s\n' "$1" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+(\.[0-9A-Za-z]+)*)?$'
}

version=""
dir="${EDICT_INSTALL_DIR:-}"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --version)
      [ "$#" -ge 2 ] || die "--version needs a value, for example --version 1.2.0"
      version="$2"
      [ -n "$version" ] || die "--version needs a value, for example --version 1.2.0"
      shift 2
      ;;
    --dir)
      [ "$#" -ge 2 ] || die "--dir needs a directory"
      dir="$2"
      [ -n "$dir" ] || die "--dir needs a directory"
      shift 2
      ;;
    -h | --help)
      # The comment block at the top of this file, without the shebang.
      awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "$0"
      exit 0
      ;;
    *)
      die "unknown argument $1; usage: sh install-edict.sh [--version X.Y.Z] [--dir DIR]"
      ;;
  esac
done

if [ -z "$dir" ]; then
  [ -n "${HOME:-}" ] || die "HOME is not set; pass --dir"
  dir="$HOME/.local/bin"
fi
case "$dir" in
  /*) ;;
  *) dir="$(pwd)/$dir" ;;
esac

for tool in gh tar gzip uname awk grep mktemp; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool is required and not on PATH"
done
if command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$1"; }
elif command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$1"; }
else
  die "sha256sum or shasum is required and not on PATH"
fi
gh auth status >/dev/null 2>&1 || die "gh is not signed in; run gh auth login (any GitHub account can read the public $REPO)"

case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) die "this installer supports macOS and Linux; on Windows, download the zip and $BUNDLE from https://github.com/$REPO/releases and check it with gh attestation verify --bundle" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) die "no edict build for $(uname -m); releases are built for amd64 and arm64" ;;
esac
# A shell running under Rosetta reports x86_64 on Apple silicon; install the
# native build.
if [ "$os" = darwin ] && [ "$arch" = amd64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || true)" = 1 ]; then
  arch=arm64
fi

if [ -n "$version" ]; then
  is_semver "$version" || die "--version $version is not a version such as 1.2.0 or 1.2.0-rc.1"
  tag="edict-v$version"
else
  # The newest edict release, skipping drafts, prereleases and any other
  # component's releases in this repository. gh lists newest first and
  # pages through up to 1000 releases.
  tag="$(gh release list --repo "$REPO" --exclude-drafts --exclude-pre-releases --limit 1000 \
    --json tagName --jq '[.[].tagName | select(startswith("edict-v"))][0] // ""')" ||
    die "could not list the releases of $REPO"
  [ -n "$tag" ] || die "no edict release among the newest 1000 releases of $REPO; pass --version (also for a prerelease)"
  version="${tag#edict-v}"
  is_semver "$version" || die "the newest edict release tag $tag is not edict-v<semver>"
fi

archive="edict_${version}_${os}_${arch}.tar.gz"

tmp="$(mktemp -d "${TMPDIR:-/tmp}/edict-install.XXXXXX")" || die "could not make a temporary directory"
# staged is the partial copy in the install directory, set just before it
# is written, so an interrupted or failed copy never leaves it behind.
staged=""
trap 'rm -rf "$tmp"; if [ -n "$staged" ]; then rm -f "$staged"; fi' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

say "downloading $archive from $tag"
gh release download "$tag" --repo "$REPO" --dir "$tmp" --pattern "$archive" --pattern SHA256SUMS --pattern "$BUNDLE" ||
  die "could not download $archive, SHA256SUMS and $BUNDLE from release $tag"
[ -f "$tmp/$archive" ] || die "release $tag has no $archive"
[ -f "$tmp/SHA256SUMS" ] || die "release $tag has no SHA256SUMS"
[ -f "$tmp/$BUNDLE" ] || die "release $tag has no $BUNDLE; its provenance cannot be checked, not installing"

# Exactly one SHA256SUMS line must name the archive, and its digest must
# match the download. sha256sum may mark binary mode with a leading '*'.
lines="$(awk -v f="$archive" '$2 == f || $2 == "*" f { n++ } END { print n + 0 }' "$tmp/SHA256SUMS")"
case "$lines" in
  0) die "SHA256SUMS in $tag does not list $archive; not installing" ;;
  1) ;;
  *) die "SHA256SUMS in $tag lists $archive $lines times; not installing" ;;
esac
want="$(awk -v f="$archive" '$2 == f || $2 == "*" f { print $1 }' "$tmp/SHA256SUMS")"
case "$want" in
  *[!0-9a-f]*) die "SHA256SUMS in $tag has a malformed digest for $archive; not installing" ;;
esac
[ "${#want}" -eq 64 ] || die "SHA256SUMS in $tag has a malformed digest for $archive; not installing"
got="$(sha256 "$tmp/$archive")" || die "could not hash $archive"
got="${got%% *}"
[ "$got" = "$want" ] || die "checksum mismatch for $archive: SHA256SUMS says $want, the download is $got; not installing"
say "checksum ok: $got"

if ! out="$(gh attestation verify "$tmp/$archive" --bundle "$tmp/$BUNDLE" --repo "$REPO" \
  --signer-workflow "$SIGNER_WORKFLOW" \
  --source-ref "refs/tags/$tag" \
  --deny-self-hosted-runners 2>&1)"; then
  printf '%s\n' "$out" >&2
  die "build provenance for $archive did not verify; not installing"
fi
say "provenance ok: built by $SIGNER_WORKFLOW from $tag"

mkdir "$tmp/x"
tar -xzf "$tmp/$archive" -C "$tmp/x" edict || die "could not extract edict from $archive"
bin="$tmp/x/edict"
if [ ! -f "$bin" ] || [ -L "$bin" ]; then
  die "$archive does not hold a regular edict binary; not installing"
fi
chmod 0755 "$bin"

reported="$("$bin" version 2>/dev/null)" || die "the downloaded edict does not run on this machine"
case "$reported" in
  "edict $version ("*) ;;
  *) die "the downloaded edict reports \"$reported\", not edict $version; not installing" ;;
esac

mkdir -p "$dir" || die "could not create $dir"
[ ! -d "$dir/edict" ] || die "$dir/edict is a directory; pass --dir"
# mktemp creates the staging file new and unpredictable, so nothing planted
# in a shared directory can redirect the copy.
staged="$(mktemp "$dir/.edict.install.XXXXXX")" || die "could not write to $dir"
cp "$bin" "$staged" || die "could not write to $dir"
chmod 0755 "$staged" || die "could not make $staged executable"
mv -f "$staged" "$dir/edict" || die "could not move edict into $dir"
staged=""

say "installed $reported to $dir/edict"
case ":${PATH:-}:" in
  *":$dir:"*) ;;
  *) say "$dir is not on your PATH; add it, for example: export PATH=\"$dir:\$PATH\"" ;;
esac
