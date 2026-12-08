package contextengine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"otto/internal/backup/archivefs"
	"otto/internal/core"
)

const skillBackupDirectory = "skills-backup"

// SkillBackupsKept is the retention shared by bundled installs and deletion.
const SkillBackupsKept = 3

// ReserveSkillBackup creates an empty copy target for a bundled install.
func ReserveSkillBackup(root *os.Root, name string) (string, error) {
	if err := ensureSkillBackupDirectory(root); err != nil {
		return "", err
	}
	for {
		dest := filepath.Join(skillBackupDirectory, skillBackupName(name))
		err := root.Mkdir(dest, 0777)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return dest, err
	}
}

func skillBackupName(name string) string {
	return fmt.Sprintf("%s-%d-%s", name, max(time.Now().Unix(), 0), core.NewID())
}

func ensureSkillBackupDirectory(root *os.Root) error {
	if err := root.Mkdir(skillBackupDirectory, 0777); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := root.Lstat(skillBackupDirectory)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", skillBackupDirectory)
	}
	return nil
}

func moveSkillToBackup(root *os.Root, name string) error {
	if err := ensureSkillBackupDirectory(root); err != nil {
		return err
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	// The kernel reserves the final name as it moves the live tree. Even an
	// empty directory created by another caller must stay untouched.
	return archivefs.RenameChildrenNoReplace(dir, "skills", name, skillBackupDirectory, skillBackupName(name))
}

// PruneSkillBackups retains the latest backups for the exact skill name.
// Older releases used a timestamp with no ID, so those names still count.
func PruneSkillBackups(root *os.Root, name string, keep int) {
	info, err := root.Lstat(skillBackupDirectory)
	if err != nil || !info.IsDir() {
		return
	}
	files, err := fs.ReadDir(root.FS(), skillBackupDirectory)
	if err != nil {
		return
	}
	type entry struct {
		name, id string
		seconds  uint64
	}
	var entries []entry
	for _, file := range files {
		suffix, matched := strings.CutPrefix(file.Name(), name+"-")
		if !matched || !file.IsDir() {
			continue
		}
		stamp, id, hasID := strings.Cut(suffix, "-")
		if hasID && (len(id) != 26 || !backupID(id)) {
			continue
		}
		seconds, err := strconv.ParseUint(stamp, 10, 64)
		if err == nil {
			entries = append(entries, entry{file.Name(), id, seconds})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].seconds != entries[j].seconds {
			return entries[i].seconds > entries[j].seconds
		}
		return entries[i].id > entries[j].id
	})
	for _, old := range entries[min(keep, len(entries)):] {
		_ = root.RemoveAll(filepath.Join(skillBackupDirectory, old.name))
	}
}

func backupID(id string) bool {
	for _, r := range id {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}
