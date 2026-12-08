//go:build darwin

package secretpaths

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The checked-in oracle includes macOS system-path canonicalization. Each case
// originally ran in a fresh Rust process; explicit sets avoid process cache here.
func TestActualSourcePolicyOracle(t *testing.T) {
	var inputs struct {
		Setup struct {
			Directories []string
			Symlinks    map[string]string
		}
		Cases []struct {
			Name, Cwd string
			Env       struct {
				Home    string
				DataDir string `json:"data_dir"`
				LogDir  string `json:"log_dir"`
			}
			Paths      []string
			Identities []struct {
				MetadataPath  string `json:"metadata_path"`
				CandidatePath string `json:"candidate_path"`
			}
		}
	}
	raw, err := os.ReadFile("oracle-inputs.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &inputs); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile("oracle-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []map[string]any
	if err = json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp("/private/tmp", "otto-secret-oracle-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	expand := func(s string) string { return strings.ReplaceAll(s, "$ROOT", root) }
	for _, dir := range inputs.Setup.Directories {
		if err = os.MkdirAll(root+"/"+dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range inputs.Setup.Symlinks {
		if err = os.Symlink(target, root+"/"+name); err != nil {
			t.Fatal(err)
		}
	}
	for i, c := range inputs.Cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Chdir(expand(c.Cwd))
			env := Env{Home: expand(c.Env.Home), DataDir: expand(c.Env.DataDir), LogDir: expand(c.Env.LogDir)}
			set := NewProtectedSet(env)
			results := []map[string]any{}
			for _, path := range c.Paths {
				p := expand(path)
				results = append(results, map[string]any{"path": p, "strip_firmlink": StripFirmlink(p), "canonicalize_prospective": CanonicalizeProspective(p), "is_denied_file": set.IsDeniedFile(p), "is_denied_dir": set.IsDeniedDir(p), "in_protected_dir": set.InProtectedDir(p), "contains_protected_dir": set.ContainedIn(p), "subtree_root_denial": set.SubtreeRootDenial(p)})
			}
			ids := []map[string]any{}
			for _, item := range c.Identities {
				p := expand(item.MetadataPath)
				info, e := os.Stat(p)
				if e != nil {
					t.Fatal(e)
				}
				id := MetadataID(info)
				ids = append(ids, map[string]any{"metadata_path": p, "candidate_path": expand(item.CandidatePath), "has_metadata_identity": id != nil, "is_protected_dir": set.IsProtectedDir(expand(item.CandidatePath), id)})
			}
			actual := map[string]any{"name": c.Name, "source_sha256": "7466286b020d05d2d4ed7ce5ca487e2d12c4b8f7576ecf94c6eeaaa05690c8e0", "home_dir": homeDir(env), "otto_data_dirs": OttoDataDirs(env), "results": results, "identities": ids}
			encoded, e := json.Marshal(actual)
			if e != nil {
				t.Fatal(e)
			}
			encoded = []byte(strings.ReplaceAll(string(encoded), root, "$ROOT"))
			var got map[string]any
			if e = json.Unmarshal(encoded, &got); e != nil {
				t.Fatal(e)
			}
			for k, v := range want[i] {
				if !reflect.DeepEqual(got[k], v) {
					t.Errorf("%s: actual=%v source=%v", k, got[k], v)
				}
			}
		})
	}
}
