package adoption

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"otto/internal/desktop/ownedchild"
	"path/filepath"
)

type activationReceipt struct {
	Version         int             `json:"version"`
	Generation      string          `json:"generation"`
	PreparedSHA256  string          `json:"prepared_sha256"`
	ProfileIdentity ProfileIdentity `json:"profile_identity"`
}

func (p *Prepared) activationBytes() []byte {
	b, _ := json.Marshal(activationReceipt{1, p.receipt.Selection.Generation, p.receiptSHA, p.receipt.Selection.ProfileIdentity})
	return b
}
func (p *Prepared) checkActivationMarker() error {
	raw, err := readRegular(filepath.Join(p.ProfileDirectory(), ActivationMarker), p.receipt.Selection.OwnerUID)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, p.activationBytes()) {
		return errRecovery
	}
	return nil
}
func (p *Prepared) ActivateNormal(ctx context.Context, owner OriginalOwner) (*Activation, error) {
	if owner == nil {
		return nil, errRecovery
	}
	unlock, err := p.lockJournal(ctx)
	if err != nil {
		return nil, err
	}
	s := p.receipt.Selection
	if err := p.bound(ctx, s.Generation, s.EnvelopeSHA256, s.TypedPlanSHA256); err != nil {
		unlock()
		return nil, err
	}
	if p.journal.Phase != "data_ready" && p.journal.Phase != "committed" {
		unlock()
		return nil, errRecovery
	}
	unlock()
	if err := owner.AssertExclusive(ctx, s.Generation); err != nil {
		return nil, err
	}
	if err := owner.AssertExclusive(ctx, s.Generation); err != nil {
		return nil, err
	}
	unlock, err = p.lockJournal(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := p.bound(ctx, s.Generation, s.EnvelopeSHA256, s.TypedPlanSHA256); err != nil {
		return nil, err
	}
	if p.journal.Phase != "data_ready" && p.journal.Phase != "committed" {
		return nil, errRecovery
	}
	// The validation marker's exact bytes survive as history. Only the NEW copy is
	// changed, and an adopted marker prevents ordinary unselected startup forever.
	marker := filepath.Join(p.ProfileDirectory(), validationMarker)
	history := filepath.Join(p.ProfileDirectory(), MarkerHistory)
	_, markerErr := os.Lstat(marker)
	if markerErr == nil {
		raw, err := readRegular(marker, s.OwnerUID)
		if err != nil {
			return nil, err
		}
		if old, e := readRegular(history, s.OwnerUID); e == nil {
			if !bytes.Equal(old, raw) {
				return nil, errRecovery
			}
		} else if !os.IsNotExist(e) {
			return nil, e
		} else if err = writeExclusive(history, raw); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(markerErr) {
		return nil, markerErr
	} else {
		if _, err := readRegular(history, s.OwnerUID); err != nil {
			return nil, err
		}
	}
	adopted := filepath.Join(p.ProfileDirectory(), ActivationMarker)
	if _, err := os.Lstat(adopted); os.IsNotExist(err) {
		if err = writeExclusive(adopted, p.activationBytes()); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	} else if err = p.checkActivationMarker(); err != nil {
		return nil, err
	}
	// Persist BOTH marker directory entries before a journal phase can require
	// them during recovery. File fsync alone does not persist directory names.
	if err := syncDir(p.ProfileDirectory()); err != nil {
		return nil, err
	}
	activationID := p.journal.ActivationID
	if p.journal.Phase != "committed" {
		var nonce [32]byte
		if _, err = rand.Read(nonce[:]); err != nil {
			return nil, err
		}
		issuer, captureErr := ownedchild.CaptureStartupIssuer(ctx)
		if captureErr != nil {
			return nil, captureErr
		}
		if issuer.UID != s.OwnerUID {
			return nil, errRecovery
		}
		activationID = hex.EncodeToString(nonce[:])
		p.journal.StartupIssuer = &issuer
		p.journal.ActivationID = activationID
		p.journal.Phase = "normal_starting"
		if err := p.saveJournal(); err != nil {
			return nil, err
		}
	}
	if markerErr == nil {
		if err := os.Remove(marker); err != nil {
			return nil, err
		}
	}
	if err := syncDir(p.ProfileDirectory()); err != nil {
		return nil, err
	}
	active := &Activation{prepared: p, owner: owner, id: activationID}
	p.activation = active
	return active, nil
}
func (a *Activation) ProfileDirectory() string { return a.prepared.ProfileDirectory() }
func (a *Activation) Validate(ctx context.Context) error {
	if a == nil || a.prepared == nil || a.owner == nil {
		return errRecovery
	}
	p := a.prepared
	unlock, err := p.lockJournal(ctx)
	if err != nil {
		return err
	}
	s := p.receipt.Selection
	if p.activation != a || a.id != p.journal.ActivationID || p.journal.Phase != "normal_starting" && p.journal.Phase != "committed" {
		unlock()
		return errRecovery
	}
	if err := p.bound(ctx, s.Generation, s.EnvelopeSHA256, s.TypedPlanSHA256); err != nil {
		unlock()
		return err
	}
	if err := p.checkActivationMarker(); err != nil {
		unlock()
		return err
	}
	unlock()
	return a.owner.AssertExclusive(ctx, s.Generation)
}
func (a *Activation) MarkReady(ctx context.Context, proof ReadyProof) error {
	if proof == nil {
		return errRecovery
	}
	if err := a.Validate(ctx); err != nil {
		return err
	}
	p := a.prepared
	s := p.receipt.Selection
	if err := proof.AssertReady(ctx, s.Generation, s.TargetAPIOrigin); err != nil {
		return err
	}
	if err := a.Validate(ctx); err != nil {
		return err
	}
	unlock, err := p.lockJournal(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if p.activation != a || a.id != p.journal.ActivationID || p.journal.Phase != "normal_starting" && p.journal.Phase != "committed" {
		return errRecovery
	}
	a.ready = true
	return nil
}
