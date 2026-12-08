package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/spa"
	"otto/internal/vault"
)

const envVaultGraphWorker = "OTTO_ENABLE_INSTALLED_VAULT"

type vaultGraphColumns struct {
	Paths        []string `json:"paths"`
	Titles       []string `json:"titles"`
	Types        []string `json:"types"`
	Reserved     []bool   `json:"reserved"`
	LinkSources  []string `json:"link_sources"`
	LinkTargets  []string `json:"link_targets"`
	TagPaths     []string `json:"tag_paths"`
	TagValues    []string `json:"tag_values"`
	GhostSources []string `json:"ghost_sources"`
	GhostTargets []string `json:"ghost_targets"`
}

func installedVaultGraphProjector(dataDir string, env []string) vault.GraphProjector {
	lookup := lookupEnvFrom(env)
	on, _ := lookup(envVaultGraphWorker)
	if strings.TrimSpace(on) != "1" {
		return nil
	}
	root := spa.ResolveFirstPartyPluginDir(lookup, dataDir)
	return func(ctx context.Context, rows vault.GraphProjectionRows, opts vault.GraphOpts) (*vault.GraphPayload, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		worker, err := verifiedInstalledVaultWorker(root)
		if err != nil {
			return nil, err
		}
		frame, err := encodeVaultGraph(rows, opts)
		if err != nil {
			return nil, err
		}
		callCtx, cancel := context.WithTimeout(ctx, vaultProjectionTimeout)
		defer cancel()
		cmd := exec.CommandContext(callCtx, worker)
		cmd.Env = []string{}
		cmd.Dir = filepath.Dir(worker)
		cmd.Stdin = bytes.NewReader(frame)
		cmd.WaitDelay = 100 * time.Millisecond
		var output vaultProjectionBuffer
		cmd.Stdout = &output
		if err := cmd.Run(); err != nil {
			return nil, err
		}
		var reply struct {
			Version int                 `json:"version"`
			Output  *vault.GraphPayload `json:"output"`
			Error   string              `json:"error"`
		}
		if err := json.Unmarshal(output.buf.Bytes(), &reply); err != nil ||
			reply.Version != 1 || reply.Error != "" || reply.Output == nil {
			return nil, errors.New("invalid Vault worker graph projection")
		}
		return reply.Output, nil
	}
}

func encodeVaultGraph(rows vault.GraphProjectionRows, opts vault.GraphOpts) ([]byte, error) {
	// Match the existing Vault worker's 16 MiB newline frame. Bound allocation
	// before constructing columns, then enforce the exact escaped frame size.
	bytesLowerBound := 0
	cols := vaultGraphColumns{}
	for _, note := range rows.Notes {
		typ := ""
		if note.OKFType != nil {
			typ = *note.OKFType
		}
		bytesLowerBound += len(note.Path) + len(note.Title) + len(typ) + 14
		if bytesLowerBound >= maxVaultProjectionReply {
			return nil, errors.New("Vault graph request exceeds worker limit")
		}
		cols.Paths = append(cols.Paths, note.Path)
		cols.Titles = append(cols.Titles, note.Title)
		cols.Types = append(cols.Types, typ)
		cols.Reserved = append(cols.Reserved, note.Reserved)
	}
	for _, edge := range rows.Edges {
		bytesLowerBound += len(edge.Source) + len(edge.Destination) + 6
		if bytesLowerBound >= maxVaultProjectionReply {
			return nil, errors.New("Vault graph request exceeds worker limit")
		}
		cols.LinkSources = append(cols.LinkSources, edge.Source)
		cols.LinkTargets = append(cols.LinkTargets, edge.Destination)
	}
	for _, tag := range rows.Tags {
		bytesLowerBound += len(tag.Path) + len(tag.Tag) + 6
		if bytesLowerBound >= maxVaultProjectionReply {
			return nil, errors.New("Vault graph request exceeds worker limit")
		}
		cols.TagPaths = append(cols.TagPaths, tag.Path)
		cols.TagValues = append(cols.TagValues, tag.Tag)
	}
	for _, ghost := range rows.Ghosts {
		bytesLowerBound += len(ghost.Source) + len(ghost.Destination) + 6
		if bytesLowerBound >= maxVaultProjectionReply {
			return nil, errors.New("Vault graph request exceeds worker limit")
		}
		cols.GhostSources = append(cols.GhostSources, ghost.Source)
		cols.GhostTargets = append(cols.GhostTargets, ghost.Destination)
	}
	var framed bytes.Buffer
	encoder := json.NewEncoder(&framed)
	encoder.SetEscapeHTML(false)
	options := struct {
		Mode       string `json:"mode"`
		Tags       bool   `json:"tags"`
		Orphans    *bool  `json:"orphans"`
		Reserved   bool   `json:"reserved"`
		Ghosts     bool   `json:"ghosts"`
		EdgeBudget uint64 `json:"edge_budget"`
	}{
		Mode: opts.Mode, Tags: opts.Tags, Orphans: opts.Orphans,
		Reserved: opts.Reserved, Ghosts: opts.Ghosts, EdgeBudget: opts.EdgeBudget,
	}
	input := struct {
		Version int `json:"version"`
		Input   struct {
			Columns vaultGraphColumns `json:"columns"`
			Options any               `json:"options"`
		} `json:"input"`
	}{Version: 1}
	input.Input.Columns, input.Input.Options = cols, options
	if err := encoder.Encode(input); err != nil || framed.Len() >= maxVaultProjectionReply {
		return nil, errors.New("Vault graph request exceeds worker limit")
	}
	return framed.Bytes(), nil
}
