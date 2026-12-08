package usage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Standalone engines retain their private binding beside analytics state. The
// normal host supplies SettingsManagedState so config and binding share SQLite.
type fileManagedState struct{ root string }
type fileManagedRecord struct {
	Version   int                `json:"version"`
	Config    Config             `json:"config"`
	Selection AnalyticsSelection `json:"selection"`
}

const managedRecordName = "managed-usage-selection.json"

func (f fileManagedState) Load(ctx context.Context) (AnalyticsSelection, error) {
	record, _, err := f.read(ctx)
	return record.Selection, err
}
func (f fileManagedState) read(ctx context.Context) (fileManagedRecord, os.FileInfo, error) {
	var record fileManagedRecord
	if err := ctx.Err(); err != nil {
		return record, nil, err
	}
	parent, err := openCloneDirectory(f.root)
	if errors.Is(err, unix.ENOENT) {
		return record, nil, nil
	}
	if err != nil {
		return record, nil, err
	}
	defer parent.Close()
	fd, err := unix.Openat(int(parent.Fd()), managedRecordName, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return record, nil, nil
	}
	if err != nil {
		return record, nil, err
	}
	file := os.NewFile(uintptr(fd), managedRecordName)
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return record, nil, err
	}
	if !before.Mode().IsRegular() || before.Mode().Perm() != 0600 || before.Size() > 16<<10 {
		return record, nil, errors.New("invalid owned managed usage record")
	}
	raw, err := io.ReadAll(io.LimitReader(cloneReader{ctx, file}, (16<<10)+1))
	if err != nil {
		return record, nil, err
	}
	if len(raw) > 16<<10 {
		return record, nil, errors.New("managed usage record exceeds bounded size")
	}
	if err = json.Unmarshal(raw, &record); err != nil {
		return record, nil, err
	}
	if record.Version != 1 {
		return record, nil, errors.New("unknown managed usage record version")
	}
	if err = validateAnalyticsSelection(record.Selection); err != nil {
		return record, nil, err
	}
	if record.Config.ClickHousePath == nil || *record.Config.ClickHousePath != record.Selection.Binary {
		return record, nil, errors.New("managed usage record config/binding mismatch")
	}
	after, err := file.Stat()
	if err != nil {
		return record, nil, err
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return record, nil, errors.New("managed usage record changed during read")
	}
	if err = checkCloneEntry(int(parent.Fd()), managedRecordName, before, false); err != nil {
		return record, nil, err
	}
	return record, before, nil
}
func (f fileManagedState) Commit(ctx context.Context, config Config, selection AnalyticsSelection) (err error) {
	if err = validateAnalyticsSelection(selection); err != nil {
		return err
	}
	if config.ClickHousePath == nil || *config.ClickHousePath != selection.Binary {
		return errors.New("standalone managed config/binding mismatch")
	}
	_, previous, err := f.read(ctx)
	if err != nil {
		return err
	}
	parent, err := openCloneDirectory(f.root)
	if err != nil {
		return err
	}
	defer parent.Close()
	parentInfo, err := parent.Stat()
	if err != nil {
		return err
	}
	if parentInfo.Mode().Perm()&0077 != 0 {
		return errors.New("managed usage state root must be private")
	}
	raw, err := json.Marshal(fileManagedRecord{Version: 1, Config: config, Selection: selection})
	if err != nil {
		return err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	temporary := ".managed-usage-" + hex.EncodeToString(nonce[:])
	fd, err := unix.Openat(int(parent.Fd()), temporary, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), temporary)
	temporaryInfo, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return err
	}
	defer func() {
		_ = file.Close()
		if e := checkCloneEntry(int(parent.Fd()), temporary, temporaryInfo, false); e == nil {
			err = errors.Join(err, unix.Unlinkat(int(parent.Fd()), temporary, 0))
		} else if !errors.Is(e, unix.ENOENT) {
			err = errors.Join(err, e)
		}
	}()
	if _, err = file.Write(raw); err != nil {
		return err
	}
	if err = file.Chmod(0600); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	current, err := os.Lstat(f.root)
	if err != nil || !os.SameFile(parentInfo, current) {
		return errors.Join(err, errors.New("managed usage root incarnation changed"))
	}
	if err = checkCloneEntry(int(parent.Fd()), temporary, temporaryInfo, false); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if previous == nil {
		if err = unix.Linkat(int(parent.Fd()), temporary, int(parent.Fd()), managedRecordName, 0); err != nil {
			return err
		}
	} else {
		if err = checkCloneEntry(int(parent.Fd()), managedRecordName, previous, false); err != nil {
			return err
		}
		if err = unix.Renameat(int(parent.Fd()), temporary, int(parent.Fd()), managedRecordName); err != nil {
			return err
		}
	}
	return parent.Sync()
}
func (e *Engine) analyticsDirectory(ctx context.Context, binary string) (string, error) {
	state := e.managedState
	if state == nil {
		state = e.options.ManagedState
	}
	if state == nil {
		state = fileManagedState{root: e.dir}
	}
	selection, err := state.Load(ctx)
	if err != nil {
		return "", err
	}
	if isManagedRuntimePath(e.dir, binary) {
		if err = e.verifyManagedSelectionRuntime(ctx, binary, selection); err != nil {
			return "", err
		}
	}
	if selection.Binary != "" && selection.Binary == binary {
		parent, canonicalErr := filepath.EvalSymlinks(filepath.Join(e.dir, "managed-analytics"))
		if canonicalErr != nil {
			return "", canonicalErr
		}
		if !confinedAnalyticsPath(parent, selection.DataDir) {
			return "", errors.New("managed analytics binding escaped owned clone namespace")
		}
		dir, err := openCloneDirectory(selection.DataDir)
		if err != nil {
			return "", err
		}
		defer dir.Close()
		return selection.DataDir, nil
	}
	if confinedAnalyticsPath(filepath.Join(e.dir, "managed-artifacts"), binary) {
		return "", errors.New("managed runtime has no matching committed analytics clone binding")
	}
	return filepath.Join(e.dir, "clickhouse"), nil
}
