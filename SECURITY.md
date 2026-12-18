# Security policy

`edict` sets up coding agents to work with Edict and checks that their
environment holds no cloud credentials. A flaw in it could leak a credential
or steer an agent around Edict, so we treat every report as urgent.

## Reporting a vulnerability

Do not open a public issue, pull request or discussion for a security problem.

Report it privately, by either route:

- **GitHub:** [Report a vulnerability](https://github.com/edictlabs/edict-cli/security/advisories/new)
  on this repository's Security tab.
- **Email:** hello@edictlabs.ai, with "SECURITY" at the start of the subject.

Please include:

- the `edict version` output and your OS and architecture
- what you did, what happened, and what you expected
- a proof of concept or steps to reproduce, if you have one
- whether the problem is already public or known to anyone else

## What happens next

- We acknowledge your report within 2 business days.
- We send an initial assessment within 7 days: whether we can reproduce it,
  how severe we think it is, and the next step.
- We keep you updated until it is fixed, and agree a disclosure date with you.
  Our aim is a fixed release within 90 days of the report, sooner for
  severe issues.
- Fixes ship as a new release with a GitHub security advisory. We credit you
  in the advisory unless you ask us not to.

We will not take legal action against research done in good faith under this
policy: research that avoids privacy violations, data destruction and service
disruption, touches only accounts and data you own, and gives us reasonable
time to fix the problem before you disclose it.

## Scope

In scope:

- the `edict` CLI in this repository
- `scripts/install-edict.sh` and the release archives
- the release pipeline in `.github/workflows/release.yml`, including build
  provenance and the checks the installer runs

Problems in the Edict platform (platform.edictlabs.ai) or edictlabs.ai can go
to the same address. Out of scope: reports from automated scanners with no
demonstrated impact, missing hardening headers on marketing pages, social
engineering, and denial of service.

## Supported versions

Before 1.0, only the latest release gets security fixes. Upgrade with
`brew upgrade edict` if you installed with Homebrew, or by running the
installer again; each release's notes give the exact commands.

## Verifying a release

Every release file is listed in `SHA256SUMS` and covered by a signed build
provenance attestation. See [Verify a release](README.md#verify-a-release).
A file that does not verify is not ours: do not run it, and tell us.
