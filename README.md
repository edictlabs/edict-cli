<p align="center">
  <img src="https://docs.edictlabs.ai/edictlabs-bird.svg" alt="Edict Labs" width="160">
</p>

# edict

The `edict` CLI by [Edict Labs](https://edictlabs.ai).

`edict` sets up coding agents such as Claude Code, Cursor and Codex to work
with Edict, the lane they use to change your cloud without ever holding your
credentials. It connects your agent to Edict over MCP, installs a hook that
steers cloud commands to Edict, and checks that your agent's environment holds
no cloud credentials.

## Install

Every release file is listed in `SHA256SUMS` and covered by a signed build
provenance attestation, attached to the release. The installer checks both
before it installs anything, and you can check any file yourself before you
run it. The exact commands are in each release's notes and in the
[install guide](https://docs.edictlabs.ai/start/install-cli/).

## Build from source

You need Go 1.27.4 (the version in `go.mod`). The CLI uses only the Go
standard library.

    go build ./cmd/edict
    ./edict version

A local build reports version `dev`. `scripts/edict-dist.sh` is the recipe
the release workflow runs: it cross-compiles every release target, packs the
archives and writes `SHA256SUMS`.

## Verify a release

Releases are built, signed and published from this repository by
`.github/workflows/release.yml` when an `edict-v*` tag is pushed. Each
release's notes give the exact `gh attestation verify` command for its tag:
it checks a file against the attached `edict-provenance.sigstore.json` and
confirms it was built by that workflow, from that tag, on a GitHub-hosted
runner.

## Contact

hello@edictlabs.ai. Security reports: [edictlabs.ai/security](https://edictlabs.ai/security/).

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
