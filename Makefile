.PHONY: edict edict-dist test vet

PKG := github.com/edictlabs/edict-cli
COMMIT_SHA ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
EDICT_LDFLAGS := -X $(PKG)/internal/edictcli.CommitSHA=$(COMMIT_SHA) \
	-X $(PKG)/internal/edictcli.BuildTime=$(BUILD_TIME)

# A local build with commit and build time; it reports version dev.
edict:
	go build -ldflags "$(EDICT_LDFLAGS)" -o bin/edict ./cmd/edict

# The release archives and SHA256SUMS in dist/, built by the same script the
# release workflow runs, so a local build matches a published one.
# EDICT_VERSION defaults to dev; a release version
# (make edict-dist EDICT_VERSION=1.2.0) needs a clean tree.
EDICT_VERSION ?= dev
edict-dist:
	EDICT_VERSION='$(EDICT_VERSION)' EDICT_DIST_DIR=dist scripts/edict-dist.sh

vet:
	go vet ./...

test:
	go test ./...
