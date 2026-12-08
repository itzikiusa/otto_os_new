package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var (
	versionPattern = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-rc\.(0|[1-9][0-9]*))?$`)
	sha256Pattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type selection struct {
	Kind    string            `json:"kind,omitempty"`
	Version string            `json:"version"`
	Asset   string            `json:"asset"`
	SHA256  string            `json:"sha256"`
	Package *packageSelection `json:"package,omitempty"`
	Source  *sourceBuild      `json:"source,omitempty"`
}

type packageSelection struct {
	Manifest      string `json:"manifest"`
	SHA256        string `json:"sha256"`
	ArchiveSHA256 string `json:"archive_sha256"`
}

type releaseDownload struct {
	Version string
	Asset   string
	SHA256  string
}

type releaseAsset struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

type publishedRelease struct {
	Tag         string         `json:"tag_name"`
	Draft       bool           `json:"draft"`
	Prerelease  bool           `json:"prerelease"`
	PublishedAt time.Time      `json:"published_at"`
	Assets      []releaseAsset `json:"assets"`
}

func findRelease(ctx context.Context, repo, channel, binary, archive string) (releaseDownload, error) {
	return findTaggedRelease(ctx, repo, channel, "", binary, archive)
}

func findTaggedRelease(ctx context.Context, repo, channel, tag, binary, archive string) (releaseDownload, error) {
	path := "repos/" + repo + "/releases?per_page=100"
	data, err := runGH(ctx, "api", "--hostname", "github.com", "--paginate", "--slurp", path)
	if err != nil {
		return releaseDownload{}, err
	}
	var pages [][]publishedRelease
	if err := json.Unmarshal(data, &pages); err != nil {
		return releaseDownload{}, fmt.Errorf("read release metadata for %s: %w", repo, err)
	}

	var bestVersion []string
	var chosen publishedRelease
	wantPrerelease := channel == "rc"
	for _, page := range pages {
		for _, release := range page {
			if release.Draft || release.PublishedAt.IsZero() || release.Prerelease != wantPrerelease || (tag != "" && release.Tag != tag) {
				continue
			}
			version := versionPattern.FindStringSubmatch(release.Tag)
			if version == nil || len(release.Tag) > 128 || (version[4] != "") != wantPrerelease {
				continue
			}
			for _, candidate := range release.Assets {
				if (candidate.Name == binary || candidate.Name == archive) && (bestVersion == nil || newerVersion(version, bestVersion)) {
					chosen, bestVersion = release, version
					break
				}
			}
		}
	}
	if bestVersion == nil {
		if tag != "" {
			return releaseDownload{}, fmt.Errorf("no compatible published %s release %s for %s", channel, tag, repo)
		}
		return releaseDownload{}, fmt.Errorf("no compatible published %s release for %s with asset %s or %s", channel, repo, archive, binary)
	}
	asset := binary
	for _, candidate := range chosen.Assets {
		if candidate.Name == archive {
			asset = archive
			break
		}
	}
	var digest string
	found := false
	for _, candidate := range chosen.Assets {
		if candidate.Name != asset {
			continue
		}
		if found {
			return releaseDownload{}, fmt.Errorf("%s %s lists duplicate assets named %s", repo, chosen.Tag, asset)
		}
		found = true
		value, ok := strings.CutPrefix(candidate.Digest, "sha256:")
		if !ok || !sha256Pattern.MatchString(value) {
			return releaseDownload{}, fmt.Errorf("missing or invalid GitHub SHA-256 digest for %s %s asset %s", repo, chosen.Tag, asset)
		}
		digest = value
	}
	return releaseDownload{Version: chosen.Tag, Asset: asset, SHA256: digest}, nil
}

// Semver numeric identifiers have no leading zeroes, so length and then
// lexicographic comparison give their numeric ordering without overflow.
func newerVersion(candidate, current []string) bool {
	for i := 1; i < len(candidate); i++ {
		if len(candidate[i]) != len(current[i]) {
			return len(candidate[i]) > len(current[i])
		}
		if candidate[i] != current[i] {
			return candidate[i] > current[i]
		}
	}
	return false
}

func runGH(ctx context.Context, args ...string) ([]byte, error) {
	var data bytes.Buffer
	command := ghCommand(ctx, args...)
	command.Stdout = &boundedDownload{Writer: &data, remaining: 32 * 1024 * 1024}
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("gh %s failed (%w). Check GitHub CLI authentication and catalog repository access", args[0], err)
	}
	return data.Bytes(), nil
}

func ghCommand(ctx context.Context, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, "gh", args...)
	command.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
	return command
}
