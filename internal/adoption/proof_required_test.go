package adoption

import (
	"context"
	"encoding/json"
	"os"
	"testing"
)

func TestPreparationRequiresExplicitQualificationEvidenceFields(t *testing.T) {
	for _, kind := range []string{"metadata-fk", "credentials-runtime", "credentials-outward", "native-activation"} {
		t.Run(kind, func(t *testing.T) {
			f := fixture(t)
			var artifact *PinnedFile
			var field string
			switch kind {
			case "metadata-fk":
				artifact = &f.input.Metadata
				field = "foreign_key_violations"
			case "credentials-runtime":
				artifact = &f.input.Credentials
				field = "runtime_started"
			case "credentials-outward":
				artifact = &f.input.Credentials
				field = "outward_effects"
			case "native-activation":
				artifact = &f.input.NativeManifest
				field = "native_activation_performed"
			}
			raw, err := os.ReadFile(artifact.Path)
			if err != nil {
				t.Fatal(err)
			}
			var object map[string]any
			if err = json.Unmarshal(raw, &object); err != nil {
				t.Fatal(err)
			}
			delete(object, field)
			*artifact = writeArtifact(t, artifact.Path, object)
			if _, err = Prepare(context.Background(), f.input); err == nil {
				t.Fatal("missing qualification evidence silently became false/zero success")
			}
		})
	}
}
