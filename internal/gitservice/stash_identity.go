package gitservice

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"otto/internal/core"
	"otto/internal/gitcmd"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

const stashRef = "refs/stash"
const stashJournals = "otto-stash-drop"

// Rust Vec<u8> is a JSON array, unlike Go's base64 encoding for []byte.
type stashBytes []byte

func (b stashBytes) MarshalJSON() ([]byte, error) {
	values := make([]uint16, len(b))
	for i, c := range b {
		values[i] = uint16(c)
	}
	return json.Marshal(values)
}
func (b *stashBytes) UnmarshalJSON(raw []byte) error {
	var values []uint16
	if err := json.Unmarshal(raw, &values); err != nil {
		return err
	}
	out := make(stashBytes, len(values))
	for i, c := range values {
		if c > 255 {
			return fmt.Errorf("invalid byte %d", c)
		}
		out[i] = byte(c)
	}
	*b = out
	return nil
}

type stashEntry struct {
	Old     string      `json:"old"`
	New     string      `json:"new"`
	Name    stashBytes  `json:"name"`
	Email   stashBytes  `json:"email"`
	Seconds int64       `json:"seconds"`
	Offset  int32       `json:"offset"`
	Message *stashBytes `json:"message"`
}
type stashJournal struct {
	Version   uint8        `json:"version"`
	Operation string       `json:"operation"`
	OldTarget string       `json:"old_target"`
	Before    []stashEntry `json:"before"`
	After     []stashEntry `json:"after"`
	Pins      [][2]string  `json:"pins"`
}

func stashFailure(context string, err error) error {
	return core.Error{Kind: core.Internal, Detail: fmt.Sprintf("stash %s: %v", context, err)}
}
func fullSHA1(value string) bool {
	if len(value) != 40 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
func (g *LocalGit) stashCommon(ctx context.Context) (string, error) {
	text, err := g.RunRead(ctx, []string{"rev-parse", "--path-format=absolute", "--git-common-dir"})
	if err != nil {
		return "", err
	}
	common, err := filepath.EvalSymlinks(strings.TrimRight(text, "\r\n"))
	if err != nil {
		return "", stashFailure("resolve common directory", err)
	}
	return common, nil
}
func readStashLog(common string) ([]stashEntry, error) {
	data, err := os.ReadFile(filepath.Join(common, "logs", "refs", "stash"))
	if os.IsNotExist(err) {
		return []stashEntry{}, nil
	}
	if err != nil {
		return nil, stashFailure("read reflog", err)
	}
	entries := []stashEntry{}
	for _, line := range bytes.Split(bytes.TrimSuffix(data, []byte{'\n'}), []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		if len(line) < 82 || line[40] != ' ' || line[81] != ' ' || !fullSHA1(string(line[:40])) || !fullSHA1(string(line[41:81])) {
			return nil, stashFailure("read reflog", fmt.Errorf("malformed object IDs"))
		}
		entry := stashEntry{Old: string(line[:40]), New: string(line[41:81])}
		identity, message, hasMessage := bytes.Cut(line[82:], []byte{'\t'})
		at := bytes.LastIndex(identity, []byte(" <"))
		end := bytes.LastIndex(identity, []byte("> "))
		if at < 0 || end < at+2 {
			return nil, stashFailure("read reflog", fmt.Errorf("malformed committer"))
		}
		entry.Name = append(stashBytes{}, identity[:at]...)
		entry.Email = append(stashBytes{}, identity[at+2:end]...)
		when := strings.Fields(string(identity[end+2:]))
		if len(when) != 2 {
			return nil, stashFailure("read reflog", fmt.Errorf("malformed timestamp"))
		}
		entry.Seconds, err = strconv.ParseInt(when[0], 10, 64)
		if err != nil {
			return nil, stashFailure("read reflog", err)
		}
		zone := when[1]
		if len(zone) != 5 || (zone[0] != '+' && zone[0] != '-') {
			return nil, stashFailure("read reflog", fmt.Errorf("malformed offset"))
		}
		hours, e := strconv.Atoi(zone[1:3])
		if e != nil {
			return nil, stashFailure("read reflog", e)
		}
		minutes, e := strconv.Atoi(zone[3:])
		if e != nil {
			return nil, stashFailure("read reflog", e)
		}
		entry.Offset = int32(hours*60 + minutes)
		if zone[0] == '-' {
			entry.Offset = -entry.Offset
		}
		if hasMessage && len(message) > 0 {
			value := append(stashBytes{}, message...)
			entry.Message = &value
		}
		entries = append(entries, entry)
	}
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
	return entries, nil
}
func encodeStashLog(entries []stashEntry) []byte {
	var out bytes.Buffer
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		offset := e.Offset
		sign := "+"
		if offset < 0 {
			sign = "-"
			offset = -offset
		}
		fmt.Fprintf(&out, "%s %s %s <%s> %d %s%02d%02d", e.Old, e.New, []byte(e.Name), []byte(e.Email), e.Seconds, sign, offset/60, offset%60)
		if e.Message != nil {
			out.WriteByte('\t')
			out.Write([]byte(*e.Message))
		}
		out.WriteByte('\n')
	}
	return out.Bytes()
}
func (g *LocalGit) stashTarget(ctx context.Context) (string, error) {
	symbolic, err := g.raw(ctx, []string{"symbolic-ref", "-q", stashRef}, nil, nil, localRead)
	if err != nil {
		return "", err
	}
	if symbolic.code == 0 {
		return "", core.Error{Kind: core.Conflict, Detail: "stash reference is symbolic; resolve it with Git before retrying"}
	}
	target, err := g.RunRead(ctx, []string{"rev-parse", "--verify", stashRef})
	if err != nil {
		return "", stashFailure("read reference", err)
	}
	value := strings.TrimSpace(target)
	if !fullSHA1(value) {
		return "", stashFailure("read reference", fmt.Errorf("invalid stash target"))
	}
	return value, nil
}

type stashLock struct {
	file  *os.File
	path  string
	owned bool
}

func lockStashFile(path string) (*stashLock, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, core.Error{Kind: core.Conflict, Detail: "stash is being changed by Git; retry: " + err.Error()}
	}
	return &stashLock{file, path, true}, nil
}
func (l *stashLock) close() {
	l.file.Close()
	if l.owned {
		_ = os.Remove(l.path)
		l.owned = false
	}
}
func (l *stashLock) commit(destination string, data []byte) error {
	if _, err := l.file.Write(data); err != nil {
		return err
	}
	if err := l.file.Sync(); err != nil {
		return err
	}
	if err := l.file.Close(); err != nil {
		return err
	}
	if err := os.Rename(l.path, destination); err != nil {
		return err
	}
	l.owned = false
	return syncStashDirectory(filepath.Dir(destination))
}
func syncStashDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func writeStashJournal(common string, journal stashJournal) (string, error) {
	dir := filepath.Join(common, stashJournals)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", stashFailure("create recovery directory", err)
	}
	if err := syncStashDirectory(common); err != nil {
		return "", stashFailure("sync recovery directory creation", err)
	}
	temp, err := os.CreateTemp(dir, ".journal-*")
	if err != nil {
		return "", stashFailure("create recovery record", err)
	}
	defer os.Remove(temp.Name())
	if err = json.NewEncoder(temp).Encode(journal); err == nil {
		err = temp.Sync()
	}
	closeErr := temp.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return "", stashFailure("write recovery record", err)
	}
	path := filepath.Join(dir, journal.Operation+".json")
	if err = os.Link(temp.Name(), path); err != nil {
		return "", stashFailure("publish recovery record", err)
	}
	if err = syncStashDirectory(dir); err != nil {
		return "", stashFailure("sync recovery directory", err)
	}
	return path, nil
}
func (g *LocalGit) lockStash(ctx context.Context, expectedCommon string) (*stashLock, error) {
	actual, err := g.stashCommon(ctx)
	if err != nil {
		return nil, err
	}
	if actual != expectedCommon {
		return nil, core.Error{Kind: core.Conflict, Detail: "Git repository location changed; refresh and retry"}
	}
	return lockStashFile(filepath.Join(actual, "refs", "stash.lock"))
}
func (g *LocalGit) rewriteStash(ctx context.Context, common, requested string) (string, string, []stashEntry, error) {
	lock, err := g.lockStash(ctx, common)
	if err != nil {
		return "", "", nil, err
	}
	defer lock.close()
	target, err := g.stashTarget(ctx)
	if err != nil {
		return "", "", nil, err
	}
	before, err := readStashLog(common)
	if err != nil {
		return "", "", nil, err
	}
	if len(before) == 0 || before[0].New != target {
		return "", "", nil, core.Error{Kind: core.Conflict, Detail: "stash reference and history disagree; recovery is required before Drop"}
	}
	index := -1
	for i, entry := range before {
		if entry.New == requested {
			index = i
			break
		}
	}
	if index < 0 {
		return "", "", nil, core.Error{Kind: core.Conflict, Detail: "stash " + requested + " no longer exists; refresh the list"}
	}
	if len(before) == 1 {
		return "", target, before, nil
	}
	after := append([]stashEntry{}, before[:index]...)
	after = append(after, before[index+1:]...)
	if index > 0 {
		after[index-1].Old = before[index].Old
	}
	operation := core.NewID()
	objects := map[string]bool{}
	for _, entry := range before {
		objects[entry.New] = true
	}
	ids := make([]string, 0, len(objects))
	for id := range objects {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	journal := stashJournal{1, operation, target, before, after, [][2]string{}}
	for i, id := range ids {
		journal.Pins = append(journal.Pins, [2]string{fmt.Sprintf("refs/otto/stash-drop/%s/%d", operation, i), id})
	}
	record, err := writeStashJournal(common, journal)
	if err != nil {
		return "", "", nil, err
	}
	for _, pin := range journal.Pins {
		if _, err = g.run(ctx, []string{"update-ref", pin[0], pin[1], strings.Repeat("0", 40)}, nil, nil, localWrite); err != nil {
			return "", "", nil, stashFailure("pin recovery object (original stash unchanged)", err)
		}
	}
	logPath := filepath.Join(common, "logs", "refs", "stash")
	logLock, err := lockStashFile(logPath + ".lock")
	if err != nil {
		return "", "", nil, err
	}
	defer logLock.close()
	if err = logLock.commit(logPath, encodeStashLog(after)); err == nil {
		err = lock.commit(filepath.Join(common, "refs", "stash"), []byte(after[0].New+"\n"))
	}
	if err != nil {
		return "", "", nil, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("stash update was interrupted: %v; recovery record retained at %s", err, record)}
	}
	return record, "", nil, nil
}
func validStashEntry(entry stashEntry) bool {
	return fullSHA1(entry.Old) && fullSHA1(entry.New) && !bytes.ContainsAny(entry.Name, "\n\r\x00<>") && !bytes.ContainsAny(entry.Email, "\n\r\x00<>") && (entry.Message == nil || !bytes.ContainsAny(*entry.Message, "\n\r\x00"))
}
func (g *LocalGit) recoverStash(ctx context.Context, common, record string) ([][2]string, error) {
	data, err := os.ReadFile(record)
	if err != nil {
		return nil, stashFailure("read recovery record", err)
	}
	var journal stashJournal
	if err = json.Unmarshal(data, &journal); err != nil {
		return nil, stashFailure("decode recovery record", err)
	}
	valid := journal.Version == 1 && len(journal.Before) > 0 && len(journal.After) > 0 && fullSHA1(journal.OldTarget) && journal.Operation != "" && !strings.ContainsAny(journal.Operation, "/\\\r\n\x00")
	for _, entry := range append(append([]stashEntry{}, journal.Before...), journal.After...) {
		valid = valid && validStashEntry(entry)
	}
	for _, pin := range journal.Pins {
		valid = valid && strings.HasPrefix(pin[0], "refs/otto/stash-drop/"+journal.Operation+"/") && !strings.ContainsAny(pin[0], "\r\n\t ") && fullSHA1(pin[1])
	}
	if !valid {
		return nil, stashFailure("recovery", fmt.Errorf("unsupported or inconsistent record; retained without mutation"))
	}
	lock, err := g.lockStash(ctx, common)
	if err != nil {
		return nil, err
	}
	defer lock.close()
	current, err := readStashLog(common)
	if err != nil {
		return nil, err
	}
	target, err := g.stashTarget(ctx)
	if err != nil {
		out, probeErr := g.raw(ctx, []string{"rev-parse", "-q", "--verify", stashRef}, nil, nil, localRead)
		if probeErr == nil && out.code != 0 && len(current) == 0 {
			return journal.Pins, nil
		}
		return nil, err
	}
	if reflect.DeepEqual(current, journal.Before) && target == journal.OldTarget {
		return journal.Pins, nil
	}
	sameAfter := reflect.DeepEqual(current, journal.After)
	if !sameAfter && len(current) > 0 && current[0].New == target {
		return journal.Pins, nil
	}
	if !sameAfter {
		return nil, core.Error{Kind: core.Conflict, Detail: "stash history changed outside Otto during recovery; no history overwritten; recovery refs retained (" + record + "). Inspect with git reflog before retrying"}
	}
	desired := journal.After[0].New
	if target == desired {
		return journal.Pins, nil
	}
	if target != journal.OldTarget {
		return nil, core.Error{Kind: core.Conflict, Detail: "stash target changed during recovery; recovery refs retained without overwriting Git changes"}
	}
	if err = lock.commit(filepath.Join(common, "refs", "stash"), []byte(desired+"\n")); err != nil {
		return nil, stashFailure("commit recovery; record retained", err)
	}
	return journal.Pins, nil
}
func (g *LocalGit) cleanupStash(ctx context.Context, common, record string) error {
	pins, err := g.recoverStash(ctx, common, record)
	if err != nil {
		return err
	}
	var commands strings.Builder
	commands.WriteString("start\n")
	for _, pin := range pins {
		out, err := g.raw(ctx, []string{"rev-parse", "-q", "--verify", pin[0]}, nil, nil, localRead)
		if err != nil {
			return err
		}
		if out.code == 0 {
			if strings.TrimSpace(string(out.stdout)) != pin[1] {
				return core.Error{Kind: core.Conflict, Detail: "stash recovery reference changed; record retained"}
			}
			fmt.Fprintf(&commands, "delete %s %s\n", pin[0], pin[1])
		}
	}
	commands.WriteString("prepare\ncommit\n")
	if _, err = g.run(ctx, []string{"update-ref", "--stdin"}, []byte(commands.String()), nil, localWrite); err != nil {
		return stashFailure("release recovery refs (record retained)", err)
	}
	if err = os.Remove(record); err != nil && !os.IsNotExist(err) {
		return stashFailure("remove completed recovery record", err)
	}
	if err = syncStashDirectory(filepath.Dir(record)); err != nil {
		return stashFailure("sync completed recovery", err)
	}
	return nil
}
func (g *LocalGit) recoverPendingStashes(ctx context.Context) error {
	common, err := g.stashCommon(ctx)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(filepath.Join(common, stashJournals))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return stashFailure("list recovery records", err)
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ".json" {
			if err = g.cleanupStash(ctx, common, filepath.Join(common, stashJournals, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// System Git owns packed-ref deletion. Its prepared native transaction remains
// locked while we compare the entire reflog, fencing same-OID ABA arrivals.
func (g *LocalGit) deleteSingletonStash(common, expected string, entries []stashEntry) (deleted bool, resultErr error) {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return false, core.Error{Kind: core.Upstream, Detail: "git service is shutting down"}
	}
	g.commands.Add(1)
	g.mu.Unlock()
	defer g.commands.Done()
	ctx, cancel := context.WithTimeout(g.lifecycle, 15*time.Second)
	defer cancel()
	defer func() {
		if ctx.Err() != nil {
			deleted = false
			resultErr = core.Error{Kind: core.Conflict, Detail: "Git stash transaction timed out; refresh and retry"}
		}
	}()
	cmd := gitcmd.HardenedStdCommand("update-ref", "--stdin")
	cmd.Path = g.options.GitBinary
	if !strings.ContainsRune(cmd.Path, os.PathSeparator) {
		resolved, err := exec.LookPath(cmd.Path)
		if err != nil {
			return false, stashFailure("prepare final deletion", err)
		}
		cmd.Path = resolved
	}
	cmd.Args[0] = g.options.GitBinary
	cmd.Dir = g.path
	cmd.Env = append(cmd.Env, g.options.Environment...)
	cmd.Env = append(cmd.Env, "LC_ALL=C")
	cmd.WaitDelay = 2 * time.Second
	control := newGitStopControl(ctx)
	defer control.cancel()
	input, err := cmd.StdinPipe()
	if err != nil {
		return false, stashFailure("prepare final deletion", err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return false, stashFailure("prepare final deletion", err)
	}
	borrower, err := startGitBorrowed(cmd, control, input, output)
	if err != nil {
		input.Close()
		output.Close()
		return false, stashFailure("prepare final deletion", err)
	}
	waited := false
	defer func() {
		if !waited {
			_ = borrower.join(true)
		}
	}()
	reader := bufio.NewReaderSize(output, 4096)
	line := func() (string, error) {
		data, prefix, err := reader.ReadLine()
		if prefix {
			return "", fmt.Errorf("invalid Git transaction reply")
		}
		return string(data), err
	}
	if _, err = fmt.Fprintf(input, "start\noption no-deref\ndelete refs/stash %s\nprepare\n", expected); err != nil {
		return false, stashFailure("write final transaction", err)
	}
	started, err := line()
	if err != nil {
		return false, stashFailure("read transaction start", err)
	}
	prepared, err := line()
	if err != nil {
		return false, nil
	}
	if started != "start: ok" || prepared != "prepare: ok" {
		return false, nil
	}
	current, err := readStashLog(common)
	if err != nil {
		return false, err
	}
	target, err := g.stashTarget(ctx)
	if err != nil {
		return false, err
	}
	matches := reflect.DeepEqual(current, entries) && target == expected
	decision := "abort"
	if matches {
		decision = "commit"
	}
	if _, err = fmt.Fprintln(input, decision); err != nil {
		return false, stashFailure("finish final transaction", err)
	}
	input.Close()
	answer, readErr := line()
	waitErr := borrower.join(false)
	waited = true
	if ctx.Err() != nil {
		return false, core.Error{Kind: core.Conflict, Detail: "Git stash transaction timed out; refresh and retry"}
	}
	if readErr != nil || waitErr != nil || answer != decision+": ok" {
		return false, core.Error{Kind: core.Conflict, Detail: "Git could not finish stash deletion; refresh the list before retrying"}
	}
	return matches, nil
}
func (g *LocalGit) StashDrop(ctx context.Context, requested string) (string, error) {
	if !fullSHA1(requested) {
		return "", invalid("identity-safe stash Drop currently requires a full SHA-1 object ID")
	}
	format, err := g.RunRead(ctx, []string{"rev-parse", "--show-object-format"})
	if err != nil {
		return "", err
	}
	storage, err := g.raw(ctx, []string{"config", "--get", "extensions.refStorage"}, nil, nil, localRead)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(format) != "sha1" || (storage.code == 0 && strings.TrimSpace(string(storage.stdout)) != "files") {
		return "", invalid("identity-safe stash Drop supports files/SHA-1 repositories; use native Git for this repository format")
	}
	common, err := g.stashCommon(ctx)
	if err != nil {
		return "", err
	}
	for attempt := 0; attempt < 3; attempt++ {
		record, expected, entries, err := g.rewriteStash(g.lifecycle, common, requested)
		if err != nil {
			return "", err
		}
		if record != "" {
			if err = g.cleanupStash(g.lifecycle, common, record); err != nil {
				return "", err
			}
			return "Dropped stash " + requested, nil
		}
		deleted, err := g.deleteSingletonStash(common, expected, entries)
		if err != nil {
			return "", err
		}
		if deleted {
			return "Dropped stash " + requested, nil
		}
	}
	return "", core.Error{Kind: core.Conflict, Detail: "stash changed while deleting; refresh and retry"}
}
