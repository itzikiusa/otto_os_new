package adoption

import (
	"context"
	"path/filepath"
	"time"
)

// IndexedDBOriginVerification is readonly producer-format evidence, not a
// browser-store/path authority. No database must exist or be opened to verify
// an explicitly selected first-party origin (including empty histories).
type IndexedDBOriginVerification struct {
	OriginBindingVerified bool   `json:"both_origin_tuples_and_directory_hashes_verified"`
	SourceOrigin          string `json:"source_origin_verified"`
	SaltSHA256            string `json:"salt_sha256"`
	OriginMetadataSHA256  string `json:"origin_metadata_sha256"`
	TopDirectory          string `json:"top_directory"`
	ClientDirectory       string `json:"client_directory"`
}

// VerifyIndexedDBOrigin reuses the same bounded opened-FD metadata reader and
// actual WebKit producer parser as CaptureBoundIndexedDBStore. It never creates
// a store, discovers a default profile or connects SQLite to a source file.
func VerifyIndexedDBOrigin(ctx context.Context, origins, top, client, byteOrder string) (IndexedDBOriginVerification, error) {
	var empty IndexedDBOriginVerification
	if ctx == nil {
		return empty, idbCaptureFailure("origin_lifetime_required")
	}
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	if !idbCaptureOriginDirectory.MatchString(top) || !idbCaptureOriginDirectory.MatchString(client) || (byteOrder != "little" && byteOrder != "big") {
		return empty, idbCaptureFailure("explicit_origin_selection_required")
	}
	if e := idbCaptureCanonical(origins, true); e != nil {
		return empty, e
	}
	directory := filepath.Join(origins, top, client)
	if e := idbCaptureCanonical(directory, true); e != nil {
		return empty, e
	}
	bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	saltPath, originPath := filepath.Join(origins, "salt"), filepath.Join(directory, "origin")
	salt, beforeSalt, e := idbCaptureSmallMetadata(bounded, saltPath)
	if e != nil {
		return empty, e
	}
	raw, beforeOrigin, e := idbCaptureSmallMetadata(bounded, originPath)
	if e != nil {
		return empty, e
	}
	if e = idbCaptureVerifyOrigin(raw, salt, top, client, byteOrder); e != nil {
		return empty, e
	}
	_, afterSalt, e := idbCaptureSmallMetadata(bounded, saltPath)
	if e != nil {
		return empty, e
	}
	_, afterOrigin, e := idbCaptureSmallMetadata(bounded, originPath)
	if e != nil {
		return empty, e
	}
	if beforeSalt != afterSalt || beforeOrigin != afterOrigin {
		return empty, idbCaptureChanged
	}
	return IndexedDBOriginVerification{OriginBindingVerified: true, SourceOrigin: idbCaptureSourceOrigin, SaltSHA256: beforeSalt.SHA256, OriginMetadataSHA256: beforeOrigin.SHA256, TopDirectory: top, ClientDirectory: client}, nil
}
