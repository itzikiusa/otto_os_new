package adoption

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/desktop/ownedchild"
	"path/filepath"
)

type journalRecord struct {
	Version             int                       `json:"version"`
	Generation          string                    `json:"generation"`
	EnvelopeSHA256      string                    `json:"envelope_sha256"`
	TypedPlanSHA256     string                    `json:"typed_plan_sha256"`
	Phase               string                    `json:"phase"`
	ActivationID        string                    `json:"activation_id,omitempty"`
	LeaseHash           string                    `json:"lease_hash,omitempty"`
	ReadbackSHA256      string                    `json:"readback_sha256,omitempty"`
	TargetReceiptSHA256 string                    `json:"target_receipt_sha256,omitempty"`
	StoreUUID           string                    `json:"store_uuid,omitempty"`
	StartupIssuer       *ownedchild.StartupIssuer `json:"startup_issuer,omitempty"`
}

func (p *Prepared) validateJournal() error {
	j, s := p.journal, p.receipt.Selection
	if j.Version != 1 || j.Generation != s.Generation || j.EnvelopeSHA256 != s.EnvelopeSHA256 || j.TypedPlanSHA256 != s.TypedPlanSHA256 {
		return errRecovery
	}
	if j.Phase == "normal_starting" || j.Phase == "committed" {
		if !digestPattern.MatchString(j.ActivationID) {
			return errRecovery
		}
	} else if j.ActivationID != "" {
		return errRecovery
	}
	if j.StartupIssuer != nil {
		if j.Phase != "normal_starting" && j.Phase != "committed" || !ownedchild.ValidStartupIssuer(*j.StartupIssuer) || j.StartupIssuer.UID != s.OwnerUID {
			return errRecovery
		}
	}
	switch j.Phase {
	case "prepared":
		if j.LeaseHash != "" || j.ReadbackSHA256 != "" || j.TargetReceiptSHA256 != "" || j.StoreUUID != "" {
			return errRecovery
		}
	case "writing", "blocked":
		if !digestPattern.MatchString(j.LeaseHash) || j.ReadbackSHA256 != "" || j.TargetReceiptSHA256 != "" || j.StoreUUID != "" {
			return errRecovery
		}
	case "data_ready", "normal_starting", "committed":
		if !digestPattern.MatchString(j.LeaseHash) || j.ReadbackSHA256 != s.TypedPlanSHA256 || !uuidPattern.MatchString(j.StoreUUID) || j.TargetReceiptSHA256 != targetReceiptSHA(s, j.StoreUUID) {
			return errRecovery
		}
	default:
		return errRecovery
	}
	return nil
}
func (p *Prepared) bound(ctx context.Context, generation, envelope, plan string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.checkIdentity(); err != nil {
		return err
	}
	s := p.receipt.Selection
	if generation != s.Generation || envelope != s.EnvelopeSHA256 || plan != s.TypedPlanSHA256 {
		return errRecovery
	}
	return p.validateJournal()
}
func (p *Prepared) saveJournal() error {
	raw, err := json.Marshal(p.journal)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(p.directory, ".journal-")
	if err != nil {
		return err
	}
	name := file.Name()
	defer os.Remove(name)
	if err = file.Chmod(0600); err == nil {
		_, err = file.Write(raw)
	}
	if err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return err
	}
	// Existing journal must remain a private regular file, never a symlink target.
	if _, err = privateInfo(filepath.Join(p.directory, "journal.json"), p.receipt.Selection.OwnerUID, false); err != nil {
		return err
	}
	if err = os.Rename(name, filepath.Join(p.directory, "journal.json")); err != nil {
		return err
	}
	return syncDir(p.directory)
}
func (j *Journal) Status(ctx context.Context, generation, envelope, plan string) (string, error) {
	p := j.prepared
	unlock, err := p.lockJournal(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := p.bound(ctx, generation, envelope, plan); err != nil {
		return "", err
	}
	switch p.journal.Phase {
	case "prepared":
		return "pending", nil
	case "normal_starting":
		return "data_ready", nil
	default:
		return p.journal.Phase, nil
	}
}
func (j *Journal) Begin(ctx context.Context, generation, envelope, plan, leaseHash string) error {
	p := j.prepared
	unlock, err := p.lockJournal(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := p.bound(ctx, generation, envelope, plan); err != nil {
		return err
	}
	if !digestPattern.MatchString(leaseHash) {
		return errRecovery
	}
	switch p.journal.Phase {
	case "prepared":
		p.journal.Phase = "writing"
	case "data_ready":
	case "writing":
		if p.journal.LeaseHash == leaseHash {
			return nil
		}
		return errRecovery
	default:
		return errRecovery
	}
	p.journal.LeaseHash = leaseHash
	return p.saveJournal()
}
func targetReceiptSHA(s HostSelection, store string) string {
	return TargetContinuityReceiptDigest(s, store)
}

func (j *Journal) DataReady(ctx context.Context, generation, envelope, plan, readback, receipt, store string) error {
	p := j.prepared
	unlock, err := p.lockJournal(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := p.bound(ctx, generation, envelope, plan); err != nil {
		return err
	}
	if readback != plan || !uuidPattern.MatchString(store) || receipt != targetReceiptSHA(p.receipt.Selection, store) {
		return errRecovery
	}
	switch p.journal.Phase {
	case "writing":
	case "data_ready":
		if p.journal.ReadbackSHA256 == readback && p.journal.TargetReceiptSHA256 == receipt && p.journal.StoreUUID == store {
			return nil
		}
		return errRecovery
	default:
		return errRecovery
	}
	p.journal.Phase = "data_ready"
	p.journal.ReadbackSHA256 = readback
	p.journal.TargetReceiptSHA256 = receipt
	p.journal.StoreUUID = store
	return p.saveJournal()
}
func (j *Journal) Abort(ctx context.Context, generation string, complete bool) error {
	p := j.prepared
	unlock, err := p.lockJournal(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	s := p.receipt.Selection
	if err := p.bound(ctx, generation, s.EnvelopeSHA256, s.TypedPlanSHA256); err != nil {
		return err
	}
	if p.journal.Phase != "writing" {
		return errRecovery
	}
	if complete {
		p.journal.Phase = "prepared"
		p.journal.LeaseHash = ""
	} else {
		p.journal.Phase = "blocked"
	}
	return p.saveJournal()
}
func (j *Journal) Commit(ctx context.Context, generation, envelope, plan, readback string) error {
	p := j.prepared
	unlock, err := p.lockJournal(ctx)
	if err != nil {
		return err
	}
	if err = p.bound(ctx, generation, envelope, plan); err != nil {
		unlock()
		return err
	}
	active := p.activation
	if p.journal.Phase != "normal_starting" || readback != plan || active == nil || !active.ready || active.id != p.journal.ActivationID {
		unlock()
		return errRecovery
	}
	unlock()
	if err = active.Validate(ctx); err != nil {
		return err
	}
	unlock, err = p.lockJournal(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err = p.bound(ctx, generation, envelope, plan); err != nil {
		return err
	}
	if p.activation != active || !active.ready || p.journal.Phase != "normal_starting" || active.id != p.journal.ActivationID {
		return errRecovery
	}
	p.journal.Phase = "committed"
	return p.saveJournal()
}
