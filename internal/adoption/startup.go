package adoption

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"otto/internal/desktop/ownedchild"
	"path/filepath"
	"strconv"
	"sync"
)

type startupKind uint8

const (
	startupFirst startupKind = iota + 1
	startupCommitted
)

// StartupAdmission is opaque Go authority derived from actual qualified durable
// state. A JSON-decoded/zero value cannot grant startup. It is not native-ready
// proof or permission to reimport an already committed profile.
type StartupAdmission struct {
	mu                                              sync.Mutex
	kind                                            startupKind
	directory, receiptSHA, generation, activationID string
	profile                                         ProfileIdentity
	uid                                             uint32
	control                                         *ownedchild.ControlAuthority
	claim                                           ownedchild.StartupClaim
	boundOrigin                                     string
	releaseState                                    bool
}

// StartupClaim is metadata issued only while the actual original owner remains
// retained. The child must independently check its original control and state.
func (a *Activation) StartupClaim(ctx context.Context) (ownedchild.StartupClaim, error) {
	if a == nil || ctx == nil {
		return ownedchild.StartupClaim{}, errRecovery
	}
	if err := a.Validate(ctx); err != nil {
		return ownedchild.StartupClaim{}, err
	}
	p := a.prepared
	unlock, err := p.lockJournal(ctx)
	if err != nil {
		return ownedchild.StartupClaim{}, err
	}
	defer unlock()
	if p.activation != a || p.journal.Phase != "normal_starting" || p.journal.ActivationID != a.id {
		return ownedchild.StartupClaim{}, errRecovery
	}
	s := p.receipt.Selection
	if p.journal.StartupIssuer == nil {
		return ownedchild.StartupClaim{}, errRecovery
	}
	currentIssuer, err := ownedchild.CaptureStartupIssuer(ctx)
	if err != nil {
		return ownedchild.StartupClaim{}, err
	}
	if currentIssuer != *p.journal.StartupIssuer {
		return ownedchild.StartupClaim{}, errRecovery
	}
	return ownedchild.StartupClaim{Version: 1, Generation: s.Generation, PreparedSHA256: p.receiptSHA, ActivationID: a.id, ProfileDirectory: p.ProfileDirectory(), Device: s.ProfileIdentity.Device, Inode: s.ProfileIdentity.Inode, OwnerUID: s.OwnerUID, TargetAPIOrigin: s.TargetAPIOrigin, Issuer: *p.journal.StartupIssuer}, nil
}

func admissionFor(p *Prepared, kind startupKind) *StartupAdmission {
	s := p.receipt.Selection
	return &StartupAdmission{kind: kind, directory: p.directory, receiptSHA: p.receiptSHA, generation: s.Generation, activationID: p.journal.ActivationID, profile: s.ProfileIdentity, uid: s.OwnerUID, releaseState: releasePreparedReceipt(p.receipt.Version)}
}

// CommittedStartupAdmission intentionally reads without recovery side effects.
// Original captures/old locks/native views are not permanent restart inputs.
func (p *Prepared) CommittedStartupAdmission(ctx context.Context) (*StartupAdmission, error) {
	if p == nil || ctx == nil {
		return nil, errRecovery
	}
	current, err := loadPrepared(ctx, p.directory, p.receiptSHA, true)
	if err != nil {
		return nil, err
	}
	if current.journal.Phase != "committed" {
		return nil, errRecovery
	}
	return admissionFor(current, startupCommitted), nil
}

// A marker locates a receipt but grants nothing. The actual private archived
// selection, journal, marker/history and target inode are independently checked.
func preparedAtProfile(ctx context.Context, profile string) (*Prepared, error) {
	canonical, err := filepath.EvalSymlinks(profile)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(canonical) || filepath.Base(canonical) != "profile" {
		return nil, errRecovery
	}
	raw, err := readRegular(filepath.Join(canonical, ActivationMarker), uint32(os.Getuid()))
	if err != nil {
		return nil, err
	}
	var marker activationReceipt
	if err := decode(raw, &marker); err != nil {
		return nil, err
	}
	if marker.Version != 1 || !digestPattern.MatchString(marker.PreparedSHA256) {
		return nil, errRecovery
	}
	p, err := loadPrepared(ctx, filepath.Dir(canonical), marker.PreparedSHA256, true)
	if err != nil {
		return nil, err
	}
	if p.ProfileDirectory() != canonical || marker.Generation != p.receipt.Selection.Generation || marker.ProfileIdentity != p.receipt.Selection.ProfileIdentity {
		return nil, errRecovery
	}
	return p, nil
}

// AdmitCommittedStartup is the ordinary/headless entry boundary. Unmarked
// profiles retain ordinary behavior. Uncommitted or malformed marked profiles
// never become normal just because a caller supplied their path.
// origin may be empty before a normal :0 bind; Server binds the actual listener
// origin exactly once before opening state. A supplied origin is checked now.
func AdmitCommittedStartup(ctx context.Context, profile, origin string) (*StartupAdmission, error) {
	if ctx == nil {
		return nil, errRecovery
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	marker := profile + string(os.PathSeparator) + ActivationMarker
	if _, err := os.Lstat(marker); os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	p, err := preparedAtProfile(ctx, profile)
	if err != nil {
		return nil, err
	}
	a, err := p.CommittedStartupAdmission(ctx)
	if err != nil {
		return nil, err
	}
	if origin != "" {
		if err := a.ValidateStartup(ctx, profile, origin); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// AdmitOwnedStartup requires the original inherited control's bound selection;
// metadata alone (including copied normal_starting JSON) never creates a ticket.
func AdmitOwnedStartup(ctx context.Context, control *ownedchild.ControlAuthority, claim ownedchild.StartupClaim) (*StartupAdmission, error) {
	if control == nil {
		return nil, errRecovery
	}
	if err := control.Validate(ctx, claim); err != nil {
		return nil, err
	}
	p, err := preparedAtProfile(ctx, control.DataDirectory())
	if err != nil {
		return nil, err
	}
	s := p.receipt.Selection
	if p.journal.StartupIssuer == nil || claim.Issuer != *p.journal.StartupIssuer || p.journal.Phase != "normal_starting" || claim.Version != 1 || claim.Generation != s.Generation || claim.PreparedSHA256 != p.receiptSHA || claim.ActivationID != p.journal.ActivationID || claim.ProfileDirectory != p.ProfileDirectory() || claim.Device != s.ProfileIdentity.Device || claim.Inode != s.ProfileIdentity.Inode || claim.OwnerUID != s.OwnerUID || claim.TargetAPIOrigin != s.TargetAPIOrigin {
		return nil, errRecovery
	}
	a := admissionFor(p, startupFirst)
	a.control = control
	a.claim = claim
	return a, nil
}

func (a *StartupAdmission) validateLocked(ctx context.Context, profile string) error {
	if a == nil || ctx == nil || a.kind != startupFirst && a.kind != startupCommitted || a.directory == "" {
		return errRecovery
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := loadPrepared(ctx, a.directory, a.receiptSHA, true)
	if err != nil {
		return err
	}
	canonical, err := filepath.EvalSymlinks(profile)
	if err != nil {
		return err
	}
	s := p.receipt.Selection
	if canonical != p.ProfileDirectory() || s.Generation != a.generation || s.ProfileIdentity != a.profile || s.OwnerUID != a.uid || releasePreparedReceipt(p.receipt.Version) != a.releaseState {
		return errRecovery
	}
	if a.kind == startupCommitted {
		if p.journal.Phase != "committed" {
			return errRecovery
		}
		return nil
	}
	if a.control == nil || p.journal.StartupIssuer == nil || *p.journal.StartupIssuer != a.claim.Issuer || p.journal.ActivationID != a.activationID || p.journal.Phase != "normal_starting" && p.journal.Phase != "committed" {
		return errRecovery
	}
	return a.control.Validate(ctx, a.claim)
}
func (a *StartupAdmission) ValidateProfile(ctx context.Context, profile string) error {
	if a == nil {
		return errRecovery
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.validateLocked(ctx, profile)
}

// UsesReleaseState reports the lineage only after revalidating the opaque
// ticket, canonical profile, archived proof and current journal ownership.
func (a *StartupAdmission) UsesReleaseState(ctx context.Context, profile string) (bool, error) {
	if a == nil {
		return false, errRecovery
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.validateLocked(ctx, profile); err != nil {
		return false, err
	}
	return a.releaseState, nil
}

func currentStartupOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	port, e := strconv.ParseUint(u.Port(), 10, 16)
	return ip != nil && ip.IsLoopback() && e == nil && port != 0
}

// ValidateStartup binds this boot to an actual listener origin supplied by the
// owning Server, not a page claim. First activation keeps the selected origin;
// committed restart permits a legitimate changed port without old-state replay.
func (a *StartupAdmission) ValidateStartup(ctx context.Context, profile, origin string) error {
	if a == nil {
		return errRecovery
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.validateLocked(ctx, profile); err != nil {
		return err
	}
	if !currentStartupOrigin(origin) {
		return errors.New("adopted startup requires actual nonzero loopback HTTP origin")
	}
	if a.kind == startupFirst && origin != a.claim.TargetAPIOrigin {
		return errRecovery
	}
	if a.boundOrigin != "" && a.boundOrigin != origin {
		return errors.New("adopted startup listener changed within one boot")
	}
	a.boundOrigin = origin
	return nil
}
