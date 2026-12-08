// Package adoption prepares inert NEW profile generations. It has no daemon or
// native-WebView dependencies; startup capabilities stay Go-owned. IndexedDB
// capture opens SQLite only on private clones, never on original source stores.
package adoption

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/state"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
)

type PinnedFile struct{ Path, SHA256 string }
type ProfileIdentity struct{ Device, Inode uint64 }
type Inputs struct {
	SensitiveOverlay                                                              *SensitiveOverlaySelection
	Generation, SourceProfile, Destination                                        string
	Manifest, Metadata, Credentials                                               PinnedFile
	NativeDirectory                                                               string
	NativeManifest, Envelope, Authority                                           PinnedFile
	TypedPlanSHA256, SourceOrigin, TargetOrigin, SourceAPIOrigin, TargetAPIOrigin string
	Registry                                                                      []string
	OwnerUID                                                                      uint32
}
type HostSelection struct {
	ContinuityVersion                                            int    `json:"continuity_version,omitempty"`
	IndexedDBSHA256                                              string `json:"indexed_db_sha256,omitempty"`
	Generation, EnvelopeSHA256, TypedPlanSHA256                  string
	EnvelopeJSON                                                 string          `json:"-"`
	Authority                                                    json.RawMessage `json:"-"`
	SourceOrigin, TargetOrigin, SourceAPIOrigin, TargetAPIOrigin string
	Registry                                                     []string
	OwnerUID                                                     uint32
	ProfileIdentity                                              ProfileIdentity
}

// OriginalOwner is the legacy activation capability name. CapturedOwner binds
// an independent immutable capture; it does not claim the source app has stopped.
// Keep the capture borrowed until every target child/native/profile user joins.
type OriginalOwner interface {
	AssertExclusive(context.Context, string) error
}
type ReadyProof interface {
	AssertReady(context.Context, string, string) error
}

const MarkerHistory = "OTTO_MIGRATION_VALIDATION_ORIGIN"
const ActivationMarker = "OTTO_MIGRATION_ADOPTED_PROFILE"
const validationMarker = "OTTO_MIGRATION_VALIDATION_ONLY"
const encryptedFile = "secrets.enc"

var digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var uuidPattern = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)
var errRecovery = errors.New("selected adoption requires recovery; original data retained")

type preparedReceipt struct {
	JournalLockIdentity ProfileIdentity   `json:"journal_lock_identity"`
	Version             int               `json:"version"`
	Selection           HostSelection     `json:"selection"`
	Archive             map[string]string `json:"archive"`
	InitialProfile      map[string]string `json:"initial_profile"`
}

// Legacy readers accept only 1/2. They must not run the older bootstrap on
// receipts backed by a production Rust ledger that reuses migration IDs.
func releasePreparedReceipt(version int) bool {
	return version == 3 || version == 4
}

type Prepared struct {
	mu                    sync.Mutex
	directory, receiptSHA string
	receipt               preparedReceipt
	journal               journalRecord
	activation            *Activation
}
type Journal struct{ prepared *Prepared }
type Activation struct {
	id       string
	prepared *Prepared
	owner    OriginalOwner
	ready    bool
}

func (p *Prepared) ProfileDirectory() string { return filepath.Join(p.directory, "profile") }
func (p *Prepared) ReceiptSHA256() string    { return p.receiptSHA }
func (p *Prepared) Journal() *Journal        { return &Journal{prepared: p} }
func (p *Prepared) ContinuitySelection() (HostSelection, error) {
	unlock, err := p.lockJournal(context.Background())
	if err != nil {
		return HostSelection{}, err
	}
	defer unlock()
	if p.journal.Phase == "blocked" {
		return HostSelection{}, errRecovery
	}
	if err := p.checkIdentity(); err != nil {
		return HostSelection{}, err
	}
	s := p.receipt.Selection
	s.Registry = append([]string(nil), s.Registry...)
	s.Authority = append(json.RawMessage(nil), s.Authority...)
	return s, nil
}
func (p *Prepared) checkIdentity() error {
	fi, err := privateInfo(p.ProfileDirectory(), p.receipt.Selection.OwnerUID, true)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return errRecovery
	}
	if (ProfileIdentity{Device: uint64(st.Dev), Inode: st.Ino}) != p.receipt.Selection.ProfileIdentity {
		return errRecovery
	}
	return nil
}
func digest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
func decode(raw []byte, dst any) error {
	if !json.Valid(raw) {
		return errRecovery
	}
	return json.Unmarshal(raw, dst)
}
func isWithin(parent, child string) bool {
	r, e := filepath.Rel(parent, child)
	return e == nil && (r == "." || r != ".." && !strings.HasPrefix(r, ".."+string(os.PathSeparator)))
}

// Prepare copies only after every selected proof validates. Destination is
// exclusive and separate; no constructors, credentials access or jobs run here.
func Prepare(ctx context.Context, in Inputs) (*Prepared, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !digestPattern.MatchString(in.Generation) || !digestPattern.MatchString(in.TypedPlanSHA256) || in.OwnerUID != uint32(os.Getuid()) {
		return nil, errRecovery
	}
	if err := canonicalPath(in.SourceProfile); err != nil {
		return nil, err
	}
	if err := canonicalPath(in.NativeDirectory); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(in.Destination) || filepath.Clean(in.Destination) != in.Destination {
		return nil, errRecovery
	}
	if err := canonicalPath(filepath.Dir(in.Destination)); err != nil {
		return nil, err
	}
	if isWithin(in.SourceProfile, in.Destination) || isWithin(in.Destination, in.SourceProfile) || isWithin(in.NativeDirectory, in.Destination) || isWithin(in.Destination, in.NativeDirectory) {
		return nil, errRecovery
	}
	if _, err := os.Lstat(in.Destination); !os.IsNotExist(err) {
		return nil, errors.New("new generation destination must not exist")
	}
	source, err := snapshot(ctx, in.SourceProfile, in.OwnerUID)
	if err != nil {
		return nil, err
	}
	native, err := snapshot(ctx, in.NativeDirectory, in.OwnerUID)
	if err != nil {
		return nil, err
	}
	if _, ok := source[validationMarker]; !ok {
		return nil, errRecovery
	}
	if _, ok := source[ActivationMarker]; ok {
		return nil, errRecovery
	}
	archive := map[string][]byte{}
	for name, pin := range map[string]PinnedFile{"manifest.json": in.Manifest, "metadata.json": in.Metadata, "credentials.json": in.Credentials, "native.json": in.NativeManifest, "envelope.json": in.Envelope, "authority.json": in.Authority} {
		b, e := readPinned(pin, in.OwnerUID)
		if e != nil {
			return nil, e
		}
		archive[name] = b
	}
	if err := validateProofs(in, source, native, archive); err != nil {
		return nil, err
	}
	var meta metadataProof
	if err := decode(archive["metadata.json"], &meta); err != nil {
		return nil, errRecovery
	}
	if meta.isReleaseState() {
		if err := state.VerifyReleaseProfile(ctx, filepath.Join(in.SourceProfile, "otto.db")); err != nil {
			return nil, err
		}
	}
	overlay, err := selectSensitiveOverlay(ctx, in, source, native, archive["manifest.json"])
	if err != nil {
		return nil, err
	}
	if overlay != nil {
		archive["sensitive-overlay.json"] = overlay.raw
	}
	// Persist exact private archived artifacts; no future load depends on source.
	stage, err := os.MkdirTemp(filepath.Dir(in.Destination), ".otto-adoption-stage-")
	if err != nil {
		return nil, err
	}
	installed := false
	defer func() {
		if !installed {
			_ = os.RemoveAll(stage)
		}
	}()
	if err = os.Chmod(stage, 0700); err != nil {
		return nil, err
	}
	profile := filepath.Join(stage, "profile")
	if err = os.Mkdir(profile, 0700); err != nil {
		return nil, err
	}
	if err = copySnapshot(ctx, in.SourceProfile, profile, source, in.OwnerUID); err != nil {
		return nil, err
	}
	if overlay != nil {
		if err = copySnapshot(ctx, overlay.selection.Directory, profile, overlay.payload, in.OwnerUID); err != nil {
			return nil, err
		}
		if err = restoreDirectoryModes(profile, overlay.payload); err != nil {
			return nil, err
		}
	}
	desktop := filepath.Join(profile, "desktop")
	if err = os.MkdirAll(desktop, 0700); err != nil {
		return nil, err
	}
	for _, name := range []string{"windows.json", "popouts.json", "shortcuts.json"} {
		key := "desktop/" + name
		b, e := readRegular(filepath.Join(in.NativeDirectory, "desktop", name), in.OwnerUID)
		if e != nil || digest(b) != native[key] {
			return nil, errRecovery
		}
		dest := filepath.Join(desktop, name)
		// A copied legacy desktop file is deliberately replaced only in the NEW
		// private stage by the separately captured selected native generation.
		if _, ok := source[key]; ok {
			if err = os.Remove(dest); err != nil {
				return nil, err
			}
		}
		if err = writeExclusive(dest, b); err != nil {
			return nil, err
		}
	}
	if err = restoreDirectoryModes(profile, source); err != nil {
		return nil, err
	}
	if err = os.Mkdir(filepath.Join(stage, "selection"), 0700); err != nil {
		return nil, err
	}
	archived := map[string]string{}
	for name, b := range archive {
		if err = writeExclusive(filepath.Join(stage, "selection", name), b); err != nil {
			return nil, err
		}
		archived[name] = digest(b)
	}
	fi, err := os.Stat(profile)
	if err != nil {
		return nil, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, errRecovery
	}
	continuityVersion, indexedDB, err := envelopeIndexedDB(archive["envelope.json"], in.Generation)
	if err != nil {
		return nil, err
	}
	indexedDBSHA := ""
	if indexedDB != nil {
		indexedDBSHA = indexedDB.SnapshotSHA256
	}
	receipt := preparedReceipt{Version: 1, Selection: HostSelection{ContinuityVersion: continuityVersion, IndexedDBSHA256: indexedDBSHA, Generation: in.Generation, EnvelopeSHA256: in.Envelope.SHA256, TypedPlanSHA256: in.TypedPlanSHA256, EnvelopeJSON: string(archive["envelope.json"]), Authority: append(json.RawMessage(nil), archive["authority.json"]...), SourceOrigin: in.SourceOrigin, TargetOrigin: in.TargetOrigin, SourceAPIOrigin: in.SourceAPIOrigin, TargetAPIOrigin: in.TargetAPIOrigin, Registry: append([]string(nil), in.Registry...), OwnerUID: in.OwnerUID, ProfileIdentity: ProfileIdentity{Device: uint64(st.Dev), Inode: st.Ino}}, Archive: archived}
	if overlay != nil {
		receipt.Version = 2
	}
	if meta.isReleaseState() {
		receipt.Version += 2
	}
	receipt.InitialProfile, err = snapshot(ctx, profile, in.OwnerUID)
	if err != nil {
		return nil, err
	}
	if err = writeExclusive(filepath.Join(stage, ".journal.lock"), nil); err != nil {
		return nil, err
	}
	lockInfo, err := os.Stat(filepath.Join(stage, ".journal.lock"))
	if err != nil {
		return nil, err
	}
	lockStat, ok := lockInfo.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, errRecovery
	}
	receipt.JournalLockIdentity = ProfileIdentity{Device: uint64(lockStat.Dev), Inode: lockStat.Ino}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return nil, err
	}
	if err = writeExclusive(filepath.Join(stage, "prepared.json"), raw); err != nil {
		return nil, err
	}
	j := journalRecord{Version: 1, Generation: in.Generation, EnvelopeSHA256: in.Envelope.SHA256, TypedPlanSHA256: in.TypedPlanSHA256, Phase: "prepared"}
	jraw, _ := json.Marshal(j)
	if err = writeExclusive(filepath.Join(stage, "journal.json"), jraw); err != nil {
		return nil, err
	}
	// Revalidate the complete source generations and selected pins immediately
	// before installing. A change cancels the private stage; it never mutates source.
	if err = verifySnapshot(ctx, in.SourceProfile, source, in.OwnerUID); err != nil {
		return nil, err
	}
	if err = verifySnapshot(ctx, in.NativeDirectory, native, in.OwnerUID); err != nil {
		return nil, err
	}
	for name, pin := range map[string]PinnedFile{"manifest.json": in.Manifest, "metadata.json": in.Metadata, "credentials.json": in.Credentials, "native.json": in.NativeManifest, "envelope.json": in.Envelope, "authority.json": in.Authority} {
		b, e := readPinned(pin, in.OwnerUID)
		if e != nil || digest(b) != archived[name] {
			return nil, errRecovery
		}
	}
	if err = overlay.recheck(ctx, in); err != nil {
		return nil, err
	}
	if err = syncTreeDirs(stage); err != nil {
		return nil, err
	}
	// Claim destination by exclusive mkdir, then rename its private children. The
	// selected generation is not loadable until prepared.json is installed last.
	if err = os.Mkdir(in.Destination, 0700); err != nil {
		return nil, err
	}
	claimed := true
	defer func() {
		if claimed {
			_ = os.RemoveAll(in.Destination)
		}
	}()
	for _, name := range []string{"profile", "selection", ".journal.lock", "journal.json", "prepared.json"} {
		if err = os.Rename(filepath.Join(stage, name), filepath.Join(in.Destination, name)); err != nil {
			return nil, err
		}
	}
	if err = syncDir(in.Destination); err != nil {
		return nil, err
	}
	if err = syncDir(filepath.Dir(in.Destination)); err != nil {
		return nil, err
	}
	claimed = false
	_ = os.Remove(stage)
	installed = true
	return &Prepared{directory: in.Destination, receiptSHA: digest(raw), receipt: receipt, journal: j}, nil
}

func LoadPrepared(ctx context.Context, directory, receiptSHA string) (*Prepared, error) {
	return loadPrepared(ctx, directory, receiptSHA, false)
}
func loadPrepared(ctx context.Context, directory, receiptSHA string, readonly bool) (*Prepared, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !digestPattern.MatchString(receiptSHA) {
		return nil, errRecovery
	}
	if err := canonicalPath(directory); err != nil {
		return nil, err
	}
	uid := uint32(os.Getuid())
	if _, err := privateInfo(directory, uid, true); err != nil {
		return nil, err
	}
	raw, err := readRegular(filepath.Join(directory, "prepared.json"), uid)
	if err != nil || digest(raw) != receiptSHA {
		return nil, errRecovery
	}
	var receipt preparedReceipt
	if err = decode(raw, &receipt); err != nil {
		return nil, err
	}
	s := receipt.Selection
	if s.OwnerUID != uid || !digestPattern.MatchString(s.Generation) || !digestPattern.MatchString(s.EnvelopeSHA256) || !digestPattern.MatchString(s.TypedPlanSHA256) {
		return nil, errRecovery
	}
	archiveNames, err := preparedArchiveNames(receipt.Version)
	if err != nil || len(receipt.Archive) != len(archiveNames) {
		return nil, errRecovery
	}
	for _, name := range archiveNames {
		b, e := readRegular(filepath.Join(directory, "selection", name), uid)
		if e != nil || digest(b) != receipt.Archive[name] {
			return nil, errRecovery
		}
		if name == "metadata.json" {
			var meta metadataProof
			if decode(b, &meta) != nil || meta.Generation != s.Generation || !meta.Passed ||
				(releasePreparedReceipt(receipt.Version) && !meta.isReleaseState()) ||
				(!releasePreparedReceipt(receipt.Version) && !meta.isHistoricalState()) {
				return nil, errRecovery
			}
		}
		if name == "envelope.json" {
			if digest(b) != s.EnvelopeSHA256 {
				return nil, errRecovery
			}
			receipt.Selection.EnvelopeJSON = string(b)
		}
		if name == "authority.json" {
			receipt.Selection.Authority = append(json.RawMessage(nil), b...)
		}
	}
	if err := ValidateContinuitySelection(receipt.Selection); err != nil {
		return nil, err
	}
	jr, err := readRegular(filepath.Join(directory, "journal.json"), uid)
	if err != nil {
		return nil, err
	}
	var j journalRecord
	if err = decode(jr, &j); err != nil {
		return nil, err
	}
	p := &Prepared{directory: directory, receiptSHA: receiptSHA, receipt: receipt, journal: j}
	if err = p.checkIdentity(); err != nil {
		return nil, err
	}
	unlock, err := p.lockJournal(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	j = p.journal
	switch j.Phase {
	case "prepared", "writing", "blocked":
		if err = verifyInitialTargetSnapshot(ctx, p.ProfileDirectory(), receipt.InitialProfile, uid); err != nil {
			return nil, err
		}
		if j.Phase == "writing" && !readonly {
			p.journal.Phase = "blocked"
			if err = p.saveJournal(); err != nil {
				return nil, err
			}
		}
	case "data_ready", "normal_starting", "committed":
		// DataReady may precede the explicit marker transfer. Once that
		// transfer occurred, both its mandatory adopted gate and exact original
		// inert-marker history remain required on every normal restart.
		markerPath := filepath.Join(p.ProfileDirectory(), validationMarker)
		marker, markerErr := readRegular(markerPath, uid)
		if markerErr == nil {
			if j.Phase == "committed" || digest(marker) != receipt.InitialProfile[validationMarker] {
				return nil, errRecovery
			}
		} else if !os.IsNotExist(markerErr) {
			return nil, markerErr
		}
		if j.Phase == "committed" || j.Phase == "normal_starting" || os.IsNotExist(markerErr) {
			if err = p.checkActivationMarker(); err != nil {
				return nil, err
			}
			history, readErr := readRegular(filepath.Join(p.ProfileDirectory(), MarkerHistory), uid)
			if readErr != nil || digest(history) != receipt.InitialProfile[validationMarker] {
				return nil, errRecovery
			}
		}
		// Runtime is allowed to have legitimately changed DB/settings after DataReady.
		// Archive, directory identity and activation marker still bind this generation.
		if j.Phase == "normal_starting" && !readonly {
			p.journal.Phase = "data_ready"
			p.journal.ActivationID = ""
			p.journal.StartupIssuer = nil
			if err = p.saveJournal(); err != nil {
				return nil, err
			}
		}
	default:
		return nil, errRecovery
	}
	return p, nil
}
