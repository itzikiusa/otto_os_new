package tailer

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	_ "github.com/mattn/go-sqlite3"
	"otto/internal/transcript"
)

// AgyRow is the shared transcript parser's authoritative provider usage row.
type AgyRow = transcript.AgyUsageRecord
type agySnapshot struct {
	Conversation string
	Parent, Root *string
	Rows         []AgyRow
	Mark         agyMark
}

// readAGY opens the provider database strictly read-only. The revisable tail
// overlaps 32 rows because Antigravity updates usage on live steps in place.
func readAGY(ctx context.Context, path string, previous agyMark) (out agySnapshot, err error) {
	u := url.URL{Scheme: "file", Path: path}
	q := u.Query()
	q.Set("mode", "ro")
	q.Set("_busy_timeout", "2000")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return out, err
	}
	db.SetMaxOpenConns(1)
	defer func() {
		if e := db.Close(); e != nil {
			err = e
		}
	}()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	var a, b any
	if err = tx.QueryRowContext(ctx, "SELECT (SELECT MAX(idx) FROM steps), (SELECT MAX(idx) FROM gen_metadata)").Scan(&a, &b); err != nil {
		return out, err
	}
	maxStep, err := optionalAGYIndex(a)
	if err != nil {
		return out, err
	}
	maxGen, err := optionalAGYIndex(b)
	if err != nil {
		return out, err
	}
	mark := previous
	regressed := func(seen, now *int64) bool { return seen != nil && (now == nil || *now < *seen) }
	if regressed(mark.Steps, maxStep) || regressed(mark.Gens, maxGen) {
		mark = agyMark{}
	}
	floor := func(high *int64) int64 {
		if high == nil || *high < math.MinInt64+32 {
			return math.MinInt64
		}
		return *high - 32
	}
	gens, err := readAGYBlobs(ctx, tx, "SELECT idx, data FROM gen_metadata WHERE idx > ? ORDER BY idx", floor(mark.Gens))
	if err != nil {
		return out, err
	}
	rs, err := tx.QueryContext(ctx, "SELECT data FROM trajectory_metadata_blob ORDER BY rowid ASC")
	if err != nil {
		return out, err
	}
	trajectories := [][]byte{}
	for rs.Next() {
		var value any
		if err = rs.Scan(&value); err != nil {
			break
		}
		var blob []byte
		blob, err = agyBlob(value)
		if err != nil {
			break
		}
		trajectories = append(trajectories, blob)
	}
	if err == nil {
		err = rs.Err()
	}
	closeErr := rs.Close()
	if err != nil {
		return out, err
	}
	if closeErr != nil {
		return out, closeErr
	}
	steps, err := readAGYBlobs(ctx, tx, "SELECT idx, metadata FROM steps WHERE metadata IS NOT NULL AND idx > ? ORDER BY idx", floor(mark.Steps))
	if err != nil {
		return out, err
	}
	seed := transcript.AgyParseSeed{FallbackModel: mark.Model, FirstStepTimestampMS: mark.TS}
	name := filepath.Base(path)
	conversation := transcript.LossyUTF8([]byte(strings.TrimSuffix(name, filepath.Ext(name))))
	rows := transcript.ParseAgyConversationBlobsFrom(conversation, trajectories, gens, steps, &seed)
	parent, root := transcript.ParseAgyTrajectoryLineage(trajectories)
	if err = tx.Commit(); err != nil {
		return out, err
	}
	high := func(old *int64, rows []transcript.AgyBlobRow) *int64 {
		var result *int64
		if old != nil {
			n := *old
			result = &n
		}
		for _, r := range rows {
			if result == nil || r.Index > *result {
				n := r.Index
				result = &n
			}
		}
		return result
	}
	return agySnapshot{Conversation: conversation, Parent: parent, Root: root, Rows: rows, Mark: agyMark{Steps: high(mark.Steps, steps), Gens: high(mark.Gens, gens), Model: seed.FallbackModel, TS: seed.FirstStepTimestampMS}}, nil
}
func optionalAGYIndex(value any) (*int64, error) {
	if value == nil {
		return nil, nil
	}
	n, ok := value.(int64)
	if !ok {
		return nil, fmt.Errorf("Antigravity idx: expected SQLite INTEGER, got %T", value)
	}
	return &n, nil
}
func agyBlob(value any) ([]byte, error) {
	b, ok := value.([]byte)
	if !ok {
		return nil, fmt.Errorf("Antigravity metadata: expected SQLite BLOB, got %T", value)
	}
	return append([]byte{}, b...), nil
}
func readAGYBlobs(ctx context.Context, tx *sql.Tx, query string, floor int64) ([]transcript.AgyBlobRow, error) {
	rows, err := tx.QueryContext(ctx, query, floor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []transcript.AgyBlobRow{}
	for rows.Next() {
		var index, data any
		if err = rows.Scan(&index, &data); err != nil {
			return nil, err
		}
		n, err := optionalAGYIndex(index)
		if err != nil {
			return nil, err
		}
		if n == nil {
			return nil, fmt.Errorf("Antigravity idx: unexpected NULL")
		}
		blob, err := agyBlob(data)
		if err != nil {
			return nil, err
		}
		out = append(out, transcript.AgyBlobRow{Index: *n, Data: blob})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

type agyFile struct{ Path, Fingerprint string }

func discoverAGY(home string, extra *string) []agyFile {
	dirs := []string{}
	if extra != nil {
		dirs = append(dirs, *extra)
	}
	for _, rel := range transcript.AgyHomeConversationRelativeDirs {
		dirs = append(dirs, transcript.JoinPath(home, rel))
	}
	files := []agyFile{}
	seen := map[string]bool{}
	stamp := func(info os.FileInfo) string {
		mtime := "-"
		t := info.ModTime()
		if t.Unix() >= 0 {
			mtime = strconv.FormatInt(t.Unix(), 10) // avoid UnixNano's limited year range
			sec := new(big.Int).SetInt64(t.Unix())
			sec.Mul(sec, big.NewInt(1000000000))
			sec.Add(sec, big.NewInt(int64(t.Nanosecond())))
			mtime = sec.String()
		}
		return strconv.FormatInt(info.Size(), 10) + "@" + mtime
	}
	for _, dir := range dirs {
		f, err := os.Open(dir)
		if err != nil {
			continue
		}
		entries, _ := f.ReadDir(-1)
		f.Close()
		for _, entry := range entries {
			name := entry.Name()
			if filepath.Ext(name) != ".db" || name == ".db" {
				continue
			}
			path := transcript.JoinPath(dir, name)
			meta, err := os.Stat(path)
			if err != nil || !meta.Mode().IsRegular() || meta.Size() < 100 {
				continue
			}
			stem := strings.TrimSuffix(name, ".db")
			if seen[stem] {
				continue
			}
			seen[stem] = true
			wal := "-"
			if info, err := os.Stat(path + "-wal"); err == nil {
				wal = stamp(info)
			}
			files = append(files, agyFile{path, stamp(meta) + "|" + wal})
		}
	}
	sort.Slice(files, func(i, j int) bool {
		a, b := components(files[i].Path), components(files[j].Path)
		for k := 0; k < len(a) && k < len(b); k++ {
			if a[k] != b[k] {
				return a[k] < b[k]
			}
		}
		return len(a) < len(b)
	})
	return files
}
