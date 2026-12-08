package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func ensureThreads(ctx context.Context, root string, opts installOptions) error {
	installed, err := selectedThreads(root, opts.hostUI)
	if err != nil || installed {
		return err
	}
	if _, err := installPlugin(ctx, root, "threads", installOptions{channel: "stable", prebuilt: opts.prebuilt, ifAbsent: true, hostUI: opts.hostUI}); err != nil {
		return fmt.Errorf("install a compatible Threads package on the stable or rc channel first: %w", err)
	}
	installed, err = selectedThreads(root, opts.hostUI)
	if err != nil {
		return err
	}
	if !installed {
		return errors.New("Threads is unavailable after installation")
	}
	return nil
}

func selectedThreads(root string, hostUI *hostUIABI) (bool, error) {
	dir := filepath.Join(root, "threads")
	if err := requireDirectory(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	active := filepath.Join(dir, "active.json")
	data, err := readRegular(active, maxActiveBytes)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var current selection
	if err := json.Unmarshal(data, &current); err != nil {
		return false, fmt.Errorf("read Threads selection: %w", err)
	}
	versions := filepath.Join(dir, "versions")
	if err := requireDirectory(versions); err != nil {
		return false, err
	}
	binary, _ := assetNames("threads")
	if err := verifySelection(versions, "threads", binary, current); err != nil {
		return false, fmt.Errorf("verify Threads selection: %w", err)
	}
	selected := filepath.Join(versions, current.Version)
	if err := hostUI.check(selected, "threads", current.Package); err != nil {
		return false, err
	}
	if err := verifyThreadsExports(selected, current); err != nil {
		return false, err
	}
	latest, err := readRegular(active, maxActiveBytes)
	if err != nil || !bytes.Equal(data, latest) {
		return false, errors.New("Threads selection changed during validation, retry the installation")
	}
	return true, nil
}

func verifyThreadsExports(dir string, selected selection) error {
	if selected.Package == nil {
		return errors.New("select a Threads release that includes its worker and UI")
	}
	data, err := readRegular(filepath.Join(dir, filepath.FromSlash(uiManifest)), maxManifestBytes)
	if err != nil {
		return err
	}
	var ui uiDescriptor
	if err := json.Unmarshal(data, &ui); err != nil {
		return err
	}
	for _, embed := range []struct{ name, export string }{
		{"runtimeThreadView", "default"},
		{"runtimeMentionMenu", "default"},
		{"ideRuntimeBridge", "ideRuntimeBridge"},
	} {
		if ui.Embeds[embed.name].Export != embed.export {
			return fmt.Errorf("Threads %s does not export %s", selected.Version, embed.name)
		}
	}
	return nil
}
