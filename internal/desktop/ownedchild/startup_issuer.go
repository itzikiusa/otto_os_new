package ownedchild

import (
	"context"
	"errors"
	"os"
	"otto/internal/processidentity"
)

// StartupIssuer is a persisted binding to the original activation-issuing
// process incarnation and finished image. It is metadata, not a PID controller.
// Committed restarts retain it as history without requiring that process/path.
type StartupIssuer struct {
	PID           uint32   `json:"pid"`
	BirthSeconds  uint64   `json:"birth_seconds"`
	BirthFraction uint32   `json:"birth_fraction"`
	UID           uint32   `json:"uid"`
	Executable    Artifact `json:"executable"`
}

func ValidStartupIssuer(issuer StartupIssuer) bool {
	return issuer.PID != 0 && issuer.BirthSeconds != 0 && issuer.BirthFraction < 1_000_000_000 && validArtifact(issuer.Executable)
}

// CaptureStartupIssuer observes only this actual caller, without any injected
// executable/parent selector. It rechecks kernel incarnation around SHA capture.
func CaptureStartupIssuer(ctx context.Context) (StartupIssuer, error) {
	var zero StartupIssuer
	if ctx == nil {
		return zero, errors.New("startup issuer lifetime required")
	}
	inspector, err := processidentity.NewInspector()
	if err != nil {
		return zero, err
	}
	pid := processidentity.PID(os.Getpid())
	before, err := inspector.InspectBasic(ctx, pid)
	if err != nil {
		return zero, err
	}
	if before == nil || before.Zombie || before.RealUID == nil || *before.RealUID != uint32(os.Getuid()) || before.Executable == nil {
		return zero, errors.New("actual activation issuer unavailable")
	}
	path, err := os.Executable()
	if err != nil {
		return zero, err
	}
	artifact, err := CaptureArtifact(ctx, path)
	if err != nil {
		return zero, err
	}
	selected, err := os.Stat(artifact.Path)
	if err != nil {
		return zero, err
	}
	image, err := os.Stat(*before.Executable)
	if err != nil {
		return zero, err
	}
	if !os.SameFile(selected, image) {
		return zero, errors.New("activation issuer image changed")
	}
	after, err := inspector.InspectBasic(ctx, pid)
	if err != nil {
		return zero, err
	}
	if after == nil || after.Zombie || after.Birth != before.Birth || after.RealUID == nil || *after.RealUID != *before.RealUID || after.Executable == nil {
		return zero, errors.New("activation issuer incarnation changed")
	}
	current, err := os.Stat(*after.Executable)
	if err != nil {
		return zero, err
	}
	if !os.SameFile(selected, current) {
		return zero, errors.New("activation issuer image changed during capture")
	}
	issuer := StartupIssuer{PID: uint32(pid), BirthSeconds: before.Birth.Seconds, BirthFraction: before.Birth.Fraction, UID: *before.RealUID, Executable: artifact}
	if !ValidStartupIssuer(issuer) {
		return zero, errors.New("invalid actual activation issuer binding")
	}
	return issuer, ctx.Err()
}
