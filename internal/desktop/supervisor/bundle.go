package supervisor

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Bundle is a captured full artifact set associated with the actual desktop's
// source-style sibling ottod. Hash association proves selected bytes, not code
// signing, release qualification, a successful exec or running-process identity.
// Construction reads explicit paths only: no PATH search or profile discovery.
type Bundle struct {
	desktop, daemon string
	files           []Artifact
}

func AssociateBundle(desktopExecutable string, files []Artifact) (*Bundle, error) {
	if desktopExecutable == "" || !filepath.IsAbs(desktopExecutable) {
		return nil, errors.New("captured absolute desktop executable is required")
	}
	if err := executableFile(desktopExecutable); err != nil {
		return nil, fmt.Errorf("desktop executable: %w", err)
	}
	set, err := validateArtifacts(files)
	if err != nil {
		return nil, err
	}
	b := &Bundle{desktop: desktopExecutable, daemon: rawJoin(capturedParent(desktopExecutable), "ottod"), files: append([]Artifact(nil), set.files...)}
	if err := b.verifyAssociation(); err != nil {
		return nil, err
	}
	return b, nil
}
func executableFile(path string) error {
	// current_exe is a captured host fact. Source sibling discovery does not
	// read/hash the desktop or canonicalize away a supplied executable alias.
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return errors.New("captured desktop is not an executable regular file")
	}
	return nil
}

func (b *Bundle) verifyAssociation() error {
	if b == nil || b.desktop == "" || b.daemon == "" || len(b.files) == 0 {
		return errors.New("associated finished bundle is required")
	}
	if err := executableFile(b.desktop); err != nil {
		return fmt.Errorf("desktop executable: %w", err)
	}
	buddy, err := openRegular(b.daemon)
	if err != nil {
		return fmt.Errorf("bundled ottod not found next to captured desktop executable: %w", err)
	}
	defer buddy.Close()
	buddyInfo, err := buddy.Stat()
	if err != nil {
		return err
	}
	if buddyInfo.Mode().Perm()&0111 == 0 {
		return errors.New("bundled ottod lacks execute permission")
	}
	for _, file := range b.files {
		if file.Path != "ottod" {
			continue
		}
		selected, err := openRegular(file.Source)
		if err != nil {
			return err
		}
		selectedInfo, statErr := selected.Stat()
		closeErr := selected.Close()
		if err := errors.Join(statErr, closeErr); err != nil {
			return err
		}
		if !os.SameFile(buddyInfo, selectedInfo) {
			return errors.New("selected daemon artifact is not the captured desktop's sibling ottod")
		}
		return nil
	}
	return errors.New("selected bundle has no daemon artifact")
}

// DaemonPath is the captured source sibling, suitable for an explicit trusted
// helper option after Verify. It is never the desktop executable or PATH result.
func (b *Bundle) DaemonPath() string {
	if b == nil {
		return ""
	}
	return b.daemon
}
func (b *Bundle) Artifacts() []Artifact {
	if b == nil {
		return nil
	}
	return append([]Artifact(nil), b.files...)
}

// Verify detects replacement/corruption since association. Supervisor deployment
// independently reverifies every supplied artifact immediately before staging.
func (b *Bundle) Verify() error {
	if err := b.verifyAssociation(); err != nil {
		return err
	}
	_, err := validateArtifacts(b.files)
	return err
}

// filepath.Dir/Join clean symlink/.. before the OS resolves it. Rust's source
// parent().join preserves those parent components; keep the captured alias.
func capturedParent(path string) string {
	at := strings.LastIndexByte(path, '/')
	if at == 0 {
		return "/"
	}
	if at > 0 {
		return path[:at]
	}
	return "."
}
