package clickhouse

import (
	"context"
	"errors"
	"otto/internal/dbdrivers/rawtransfer"
	"path/filepath"
)

// NativeCLIOptionsForSelectedArtifact accepts only a finished artifact selected
// by the host's existing loader. It neither discovers/downloads/builds a helper
// nor substitutes an HTTP connection. Generic file-format directions come from
// the exact observed local catalog intersected with current server discovery.
// Transport security, managed readonly, trusted local assets and verified stream
// completion remain separate gates shared by every selected format.
func NativeCLIOptionsForSelectedArtifact(ctx context.Context, binary, spool string, maximum int64) (NativeCLITransferOptions, error) {
	// Compare the observed digest to both descriptors without rereading a large
	// executable. The same no-follow/size/stability/cancellation checks apply;
	// every subsequent launch still verifies its exact selected artifact.
	var checked bool
	var observed string
	var observedErr error
	return nativeCLIOptionsForSelection(ctx, binary, spool, maximum, func(run context.Context, path, expected string) error {
		if !checked {
			checked = true
			observed, observedErr = nativeCLIArtifactDigest(run, path)
		}
		if observedErr != nil {
			return observedErr
		}
		if observed != expected {
			return errors.New("selected native client artifact changed")
		}
		return nil
	})
}
func nativeCLIOptionsForSelection(ctx context.Context, binary, spool string, maximum int64, verify func(context.Context, string, string) error) (NativeCLITransferOptions, error) {
	if e := ctx.Err(); e != nil {
		return NativeCLITransferOptions{}, e
	}
	if !filepath.IsAbs(binary) || !filepath.IsAbs(spool) || maximum <= 0 {
		return NativeCLITransferOptions{}, errors.New("selected native client requires absolute owned paths and positive bounds")
	}
	// Source loader permits user-selected symlinks. Resolve that explicit choice
	// once; the regular/no-follow artifact verifier then retains its real target.
	selected, e := filepath.EvalSymlinks(binary)
	if e != nil {
		return NativeCLITransferOptions{}, e
	}
	var failures []error
	for _, sha := range []string{nativeCLICatalogArtifactSHA, nativeCLIMaterialized2610SHA} {
		if e = ctx.Err(); e != nil {
			return NativeCLITransferOptions{}, e
		}
		if e = verify(ctx, selected, sha); e != nil {
			failures = append(failures, e)
			continue
		}
		artifact, known := nativeCLIArtifactForSHA(sha)
		if !known {
			return NativeCLITransferOptions{}, errors.New("selected native client artifact has no qualified catalog")
		}
		opts := NativeCLITransferOptions{Binary: selected, SHA256: artifact.SHA256, SpoolDirectory: spool, MaxArtifactBytes: maximum, MaxDecodedBytes: maximum, TLSQualified: artifact.TLSQualified, ManagedReadonlyQualified: artifact.ManagedReadonlyQualified, QualifiedFormats: artifact.QualifiedFormats}
		rawtransfer.MarkSelectedCatalog(&opts)
		return opts, nil
	}
	return NativeCLITransferOptions{}, errors.Join(failures...)
}
