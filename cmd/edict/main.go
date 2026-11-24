// Command edict is the Edict developer CLI. It runs on developer machines
// beside coding agents and is not part of any server image.
//
// Build with version metadata:
//
//	make edict
//
// Release archives for every supported platform, with SHA256SUMS, come from
// the same script the release workflow runs:
//
//	make edict-dist EDICT_VERSION=1.2.0
package main

import (
	"os"

	"github.com/edictlabs/edict-cli/internal/edictcli"
)

func main() {
	os.Exit(edictcli.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
