#!/usr/bin/env bash
# Build the edict developer CLI release archives and their SHA256SUMS.
#
# This is the one build recipe for edict releases: the release workflow
# (.github/workflows/release.yml), the CI dist job and `make edict-dist` all
# run it, so a local build and a published one are made the same way.
#
# Usage:
#   scripts/edict-dist.sh
#
# Environment:
#   EDICT_VERSION    release version without the "edict-v" tag prefix, for
#                    example 1.2.0 or 1.2.0-rc.1. Default "dev". Anything other
#                    than "dev" requires a clean working tree.
#   EDICT_DIST_DIR   output directory, relative to the repository root unless
#                    absolute. Default "dist".
#   SOURCE_DATE_EPOCH  build timestamp. Default: the commit time of HEAD, so
#                    two builds of one commit stamp the same time.
#
# Output, in EDICT_DIST_DIR:
#   edict_<version>_<os>_<arch>.tar.gz   (zip for windows), the binary at the root
#   install-edict.sh                     scripts/install-edict.sh, as is
#   SHA256SUMS                           sha256sum format, one line per file
#
# The installer is published with the archives and listed in SHA256SUMS, so
# the release workflow attests it with them: a developer can check the
# installer's provenance with gh attestation verify before running it.
#
# Reproducibility: the binaries are built with CGO_ENABLED=0, -trimpath, an
# empty build ID and link-time metadata taken from the commit, so the same
# commit, version and Go toolchain give byte-identical binaries on any host.
# The archives normalise owner, mode and timestamp; they are stable per host,
# but tar and zip differ between GNU and BSD userlands, so compare the
# extracted binaries, not the archives, across macOS and Linux.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$REPO_ROOT"

# Targets. windows/amd64 is a zip; the rest are tar.gz.
TARGETS=(darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64)

VERSION="${EDICT_VERSION:-dev}"
OUT="${EDICT_DIST_DIR:-dist}"
case "$OUT" in
  /*) ;;
  *) OUT="$REPO_ROOT/$OUT" ;;
esac

die() {
  echo "edict-dist: $*" >&2
  exit 1
}

# The version reaches -ldflags and file names, so it is held to semver (or
# "dev") before it is used anywhere.
semver='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+(\.[0-9A-Za-z]+)*)?$'
if [ "$VERSION" != "dev" ] && ! [[ "$VERSION" =~ $semver ]]; then
  die "EDICT_VERSION=$VERSION is not \"dev\" or a semver version such as 1.2.0 or 1.2.0-rc.1"
fi

for tool in git go zip; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool is required and not on PATH"
done
if command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$@"; }
elif command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$@"; }
else
  die "sha256sum or shasum is required and not on PATH"
fi

# A release is built from a commit, not from whatever the working tree holds.
# Untracked files count: an untracked .go file in a linked package would be
# compiled in.
# Read into a variable first: a failing git inside [ -n "$(...)" ] would not
# trip errexit and would read as a clean tree.
status="$(git status --porcelain)"
dirty=""
if [ -n "$status" ]; then
  [ "$VERSION" = "dev" ] || die "the working tree has uncommitted changes; a release version is built from a clean commit"
  dirty="-dirty"
fi
COMMIT="$(git rev-parse --short=12 HEAD)${dirty}"

EPOCH="${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct HEAD)}"
[[ "$EPOCH" =~ ^[0-9]+$ ]] || die "SOURCE_DATE_EPOCH=$EPOCH is not a Unix timestamp"
# GNU date takes -d @N, BSD date takes -r N.
utc_date() {
  date -u -d "@$EPOCH" "$1" 2>/dev/null || date -u -r "$EPOCH" "$1"
}
BUILD_TIME="$(utc_date +%Y-%m-%dT%H:%M:%SZ)"
TOUCH_STAMP="$(utc_date +%Y%m%d%H%M.%S)"

# Reproducible binaries need the exact toolchain go.mod selects: its
# toolchain directive when it has one (setup-go and GOTOOLCHAIN both switch
# to it), otherwise its go line. A go line without a patch number pins no
# exact toolchain, so a release refuses it. A release refuses any other Go;
# a dev build only says so.
want_go="$(awk '$1 == "toolchain" { print $2; exit }' go.mod)"
if [ -z "$want_go" ]; then
  go_line="$(awk '$1 == "go" { print $2; exit }' go.mod)"
  [ -n "$go_line" ] || die "go.mod has no go line"
  want_go="go$go_line"
  if ! [[ "$go_line" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] && [ "$VERSION" != "dev" ]; then
    die "go.mod's go line ($go_line) names no exact toolchain; add a toolchain directive or a patch version for a release"
  fi
fi
have_go="$(go env GOVERSION)"
if [ "$have_go" != "$want_go" ]; then
  [ "$VERSION" = "dev" ] || die "Go is $have_go; a release is built with $want_go (go.mod)"
  echo "edict-dist: warning: Go is $have_go, go.mod names $want_go; these binaries will not match a release build" >&2
fi

if tar --version 2>/dev/null | grep -q 'GNU tar'; then
  tar_normalised() { tar --format=ustar --owner=0 --group=0 --numeric-owner --mtime="@$EPOCH" "$@"; }
else
  # bsdtar (macOS). COPYFILE_DISABLE and --no-mac-metadata keep AppleDouble
  # and extended-attribute entries out of the archive.
  tar_normalised() { COPYFILE_DISABLE=1 tar --format ustar --uid 0 --gid 0 --uname '' --gname '' --no-mac-metadata "$@"; }
fi

STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT
mkdir -p "$STAGE/out"

PKG=github.com/edictlabs/edict-cli
LDFLAGS="-s -w -buildid= \
-X $PKG/internal/edictcli.ReleaseVersion=$VERSION \
-X $PKG/internal/edictcli.CommitSHA=$COMMIT \
-X $PKG/internal/edictcli.BuildTime=$BUILD_TIME"

echo "edict-dist: edict $VERSION, commit $COMMIT, built $BUILD_TIME, $have_go"

archives=()
for target in "${TARGETS[@]}"; do
  goos="${target%/*}"
  goarch="${target#*/}"
  bin=edict
  [ "$goos" = "windows" ] && bin=edict.exe
  work="$STAGE/$goos-$goarch"
  mkdir -p "$work"

  # GOFLAGS and the microarchitecture levels are pinned so a developer's
  # environment cannot change what make edict-dist produces.
  env CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" GOFLAGS=-mod=readonly \
    GOAMD64=v1 GOARM64=v8.0 \
    go build -trimpath -buildvcs=false -ldflags "$LDFLAGS" -o "$work/$bin" ./cmd/edict
  chmod 0755 "$work/$bin"
  TZ=UTC touch -t "$TOUCH_STAMP" "$work/$bin"

  name="edict_${VERSION}_${goos}_${goarch}"
  if [ "$goos" = "windows" ]; then
    archive="$name.zip"
    # zip stores local time; TZ=UTC makes it the commit time everywhere.
    # -X drops the extra fields that carry uid, gid and access times.
    (cd "$work" && TZ=UTC zip -q -X -9 "$STAGE/out/$archive" "$bin")
  else
    archive="$name.tar.gz"
    tar_normalised -C "$work" -cf - "$bin" | gzip -n -9 >"$STAGE/out/$archive"
  fi
  archives+=("$archive")
  echo "edict-dist: built $archive"
done

cp scripts/install-edict.sh "$STAGE/out/install-edict.sh"
chmod 0755 "$STAGE/out/install-edict.sh"
TZ=UTC touch -t "$TOUCH_STAMP" "$STAGE/out/install-edict.sh"

(cd "$STAGE/out" && sha256 "${archives[@]}" install-edict.sh >SHA256SUMS)

# Replace only what this script owns, so a stale archive from an earlier
# version is never left beside a SHA256SUMS that does not list it.
mkdir -p "$OUT"
rm -f "$OUT"/edict_*.tar.gz "$OUT"/edict_*.zip "$OUT/install-edict.sh" "$OUT/SHA256SUMS"
mv "$STAGE/out/"* "$OUT/"

echo "edict-dist: wrote ${#archives[@]} archives, install-edict.sh and SHA256SUMS to $OUT"
cat "$OUT/SHA256SUMS"
