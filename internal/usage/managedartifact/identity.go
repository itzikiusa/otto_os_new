package managedartifact

import (
	"context"
	"errors"
	"runtime"
)

// RuntimeIdentity identifies the expanded executable, not the packed release asset.
// Its pin is qualified from the independently repeated owned materialization.
type RuntimeIdentity struct {
	Version, OS, Arch, SHA256 string
	Bytes                     int64
}

// RuntimeCandidate can only be produced after materialization and exact verification.
// Download remains separate provenance and must never be selected as an executable.
type RuntimeCandidate struct {
	Identity RuntimeIdentity
	Download Candidate
	Path     string
}

func QualifiedRuntime(goos, goarch string) (RuntimeIdentity, error) {
	if goos != "darwin" || goarch != "arm64" {
		return RuntimeIdentity{}, errors.New("managed ClickHouse runtime is not qualified for this architecture")
	}
	return RuntimeIdentity{Version: LatestStableVersion, OS: goos, Arch: goarch,
		SHA256: "96399ddf8dd9edcfaf2807b901fcda4453059ccc8852546b4e2c49144688a63d", Bytes: 944634103}, nil
}

// Materialize never selects a binary or opens analytics data. Only a pinned
// official master from the owned acquisition namespace may be executed.
func Materialize(ctx context.Context, root string, download Candidate) (RuntimeCandidate, error) {
	pin, err := QualifiedRuntime(download.Artifact.OS, download.Artifact.Arch)
	if err != nil {
		return RuntimeCandidate{}, err
	}
	official, err := LatestStable(download.Artifact.OS, download.Artifact.Arch)
	if err != nil || official != download.Artifact {
		return RuntimeCandidate{}, errors.New("materialization requires the exact official download identity")
	}
	if runtime.GOOS != pin.OS || runtime.GOARCH != pin.Arch {
		return RuntimeCandidate{}, errors.New("materialization host does not match the qualified runtime architecture")
	}
	return materializeArtifact(ctx, root, download, pin, ownedMaterialization)
}
