// Package managedartifact prepares versioned ClickHouse artifacts without
// executing/adopting them or touching any existing binary/profile/analytics DB.
package managedartifact

import "errors"

const LatestStableVersion = "26.10.2.103"
const OfficialRelease = "https://github.com/ClickHouse/ClickHouse/releases/tag/v26.10.2.103-stable"

type Artifact struct {
	Version, OS, Arch, Name, URL, SHA256 string
	Bytes                                int64
}
type Candidate struct {
	Artifact Artifact
	Path     string
}

func LatestStable(goos, goarch string) (Artifact, error) {
	base := "https://github.com/ClickHouse/ClickHouse/releases/download/v26.10.2.103-stable/"
	if goos == "darwin" && goarch == "arm64" {
		return Artifact{LatestStableVersion, goos, goarch, "clickhouse-macos-aarch64", base + "clickhouse-macos-aarch64", "7f43a3c4d5f41e42ae6ec275c1531ca44b6018caae15217394fd85181ca1df59", 190539601}, nil
	}
	if goos == "darwin" && goarch == "amd64" {
		return Artifact{LatestStableVersion, goos, goarch, "clickhouse-macos", base + "clickhouse-macos", "8bdb041c299a849ebd9bbba72ffca925a24482abec690ae698be63818eece1ab", 200810233}, nil
	}
	return Artifact{}, errors.New("managed stable ClickHouse artifact is not yet pinned for this platform")
}
