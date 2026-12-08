package adoptionqualify

import (
	"crypto/sha512"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestReleaseAdoptionRegistryRequiresExactKnownBytes(t *testing.T) {
	var registry frozenRegistry
	for _, directory := range []string{"../state/migrations", "../state/release_migrations"} {
		files, err := os.ReadDir(directory)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			version, err := strconv.ParseInt(file.Name()[:4], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			if directory == "../state/migrations" && version > 196 {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(directory, file.Name()))
			if err != nil {
				t.Fatal(err)
			}
			sum := sha512.Sum384(raw)
			registry.Migrations = append(registry.Migrations,
				migrationEntry{Version: version, File: file.Name(), SHA384: hex.EncodeToString(sum[:])})
		}
	}
	registry.Count = len(registry.Migrations)
	if checked, err := validateRegistry(registry); err != nil || len(checked) != 258 {
		t.Fatalf("exact 258-entry release ledger not qualified: %v", err)
	}
	registry.Migrations[195].SHA384 = strings.Repeat("a", 96)
	if _, err := validateRegistry(registry); err == nil {
		t.Fatal("258-entry ledger with substituted 197 qualified")
	}
}
