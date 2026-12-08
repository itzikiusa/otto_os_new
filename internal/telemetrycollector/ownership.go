package telemetrycollector

import (
	"errors"
	"os"
	"otto/internal/processidentity"
	"path/filepath"
)

type managedIdentity struct {
	executable, config string
	uid                uint32
}
type ownership uint8

const (
	ownershipUnrelated ownership = iota
	ownershipManaged
	ownershipAmbiguous
)

var knownCollectorVersions = []string{"0.162.0", "0.163.2"}

func canonicalArgument(path string) (string, bool) {
	if !filepath.IsAbs(path) {
		return "", false
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved, true
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", false
	}
	return filepath.Join(parent, filepath.Base(path)), true
}
func managedIdentities(dir string, uid uint32) ([]managedIdentity, error) {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, err
	}
	config, ok := canonicalArgument(filepath.Join(canonical, "collector.json"))
	if !ok {
		return nil, errors.New("resolve managed collector configuration")
	}
	ids := []managedIdentity{}
	for _, version := range knownCollectorVersions {
		bin := filepath.Join(canonical, "collector-"+version, "otelcol-contrib")
		if _, err := os.Stat(bin); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return nil, err
		}
		exe, err := filepath.EvalSymlinks(bin)
		if err != nil {
			return nil, err
		}
		relative, err := filepath.Rel(canonical, exe)
		if err != nil || relative == ".." || filepath.IsAbs(relative) || len(relative) > 3 && relative[:3] == ".."+string(filepath.Separator) {
			return nil, errors.New("managed collector executable escapes its telemetry directory")
		}
		ids = append(ids, managedIdentity{exe, config, uid})
	}
	return ids, nil
}
func classifyOwnership(b processidentity.Basic, args []string, id managedIdentity) ownership {
	if b.Zombie || b.Executable == nil {
		return ownershipUnrelated
	}
	exe, err := filepath.EvalSymlinks(*b.Executable)
	if err != nil || exe != id.executable {
		return ownershipUnrelated
	}
	if b.RealUID == nil {
		return ownershipAmbiguous
	}
	if *b.RealUID != id.uid {
		return ownershipUnrelated
	}
	if len(args) != 3 || args[1] != "--config" {
		return ownershipAmbiguous
	}
	config, ok := canonicalArgument(args[2])
	if !ok {
		return ownershipAmbiguous
	}
	if config != id.config {
		return ownershipUnrelated
	}
	return ownershipManaged
}
