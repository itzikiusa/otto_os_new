package aws

import (
	"errors"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"testing"
)

// Original source: crates/otto-aws/src/paths.rs::owned_file_accepts_ulids_and_rejects_everything_else; source case SHA256 6e91d79dff31a7cb230e4bcdb8abe3be142800d292163c8c0cbd8dee186b1533.
func TestOriginalAWSCase062(t *testing.T) {
	ownedError := func(dir, stem, ext string) error { _, e := OwnedFile(dir, stem, ext); return e }
	dir := "/data/kube"
	id := core.NewID()
	p, e := OwnedFile(dir, id, "yaml")
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 1
	if filepath.Dir(p) != dir {
		t.Fatal("owned parent")
	}

	// source-assert: 2
	if filepath.Base(p) != id+".yaml" {
		t.Fatal("owned leaf")
	}
	noext, e := OwnedFile(dir, id, "")
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 3
	if !strings.HasSuffix(noext, id) {
		t.Fatal("extensionless leaf")
	}
	for _, bad := range []string{"../etc", "x/y", "01ARZ3NDEKTSV4RRFFQ69G5FA.", "", "abc"} {
		// source-assert: 4
		if ownedError(dir, bad, "yaml") == nil {
			t.Fatal("invalid stem")
		}
	}

	// source-assert: 5
	if ownedError(dir, id, "y/a") == nil {
		t.Fatal("invalid extension separator")
	}

	// source-assert: 6
	if ownedError(dir, id, "toolongext") == nil {
		t.Fatal("invalid extension length")
	}

}

// Original source: crates/otto-aws/src/paths.rs::owned_dir_creates_under_data_dir; source case SHA256 ca2f22e16ed31a7ce2b8c7205e48de6a79b003964f281fb5cdfe43bc92124574.
func TestOriginalAWSCase063(t *testing.T) {
	base := t.TempDir()
	d, e := OwnedDir(base, "kube")
	if e != nil {
		t.Fatal(e)
	}
	info, e := os.Stat(d)

	// source-assert: 1
	if e != nil || !info.IsDir() {
		t.Fatal("owned directory")
	}

	// source-assert: 2
	if filepath.Dir(d) != base {
		t.Fatal("owned directory parent")
	}

}

// Original source: crates/otto-aws/src/s3_download.rs::local_name_is_safe_leaf; source case SHA256 f0d91a560565b008f4fedf8c511cd4bb70b3919718dda6ef33db0a30dcd59038.
func TestOriginalAWSCase082(t *testing.T) {

	// source-assert: 1
	if S3LocalName("logs/2024/app.log") != "app.log" {
		t.Fatal("safe leaf")
	}

	// source-assert: 2
	if S3LocalName("a/b/") != "b" {
		t.Fatal("safe leaf")
	}

	// source-assert: 3
	if S3LocalName("../..") != "download" {
		t.Fatal("safe leaf")
	}

	// source-assert: 4
	if S3LocalName("x/..") != "download" {
		t.Fatal("safe leaf")
	}

	// source-assert: 5
	if S3LocalName("we\u0007ird\\na:me") != "weirdname" {
		t.Fatal("safe leaf")
	}

}

// Original source: crates/otto-aws/src/s3_download.rs::local_name_is_bounded_for_the_filesystem; source case SHA256 ec4112a8559b3e43318403b3b78b238da2002e61bd38265a841f7df84677b653.
func TestOriginalAWSCase083(t *testing.T) {
	long := "logs/" + strings.Repeat("é", 400) + ".csv"
	n := S3LocalName(long)

	// source-assert: 1
	if len(n) > 200 {
		t.Fatal("bounded local name")
	}

	// source-assert: 2
	if !strings.HasSuffix(n, ".csv") {
		t.Fatal("preserved extension")
	}

	// source-assert: 3
	if len(n+".01234567.otto-part") > 255 {
		t.Fatal("bounded original partial name")
	}
	noext := S3LocalName(strings.Repeat("x", 1000))

	// source-assert: 4
	if len(noext) != 200 {
		t.Fatal("extensionless bound")
	}

	// source-assert: 5
	if S3LocalName("a/report.csv") != "report.csv" {
		t.Fatal("short leaf unchanged")
	}

}

// Original source: crates/otto-aws/src/s3_download.rs::local_name_never_yields_a_dotfile; source case SHA256 bcbee6d9e97000e3d01ba2cb79af2f2150781cdf10fa600f179ffec8c9ab06a6.
func TestOriginalAWSCase084(t *testing.T) {

	// source-assert: 1
	if S3LocalName(".zshenv") != "_zshenv" {
		t.Fatal("dotfile neutralization")
	}

	// source-assert: 2
	if S3LocalName("dotfiles/.zshenv") != "_zshenv" {
		t.Fatal("dotfile neutralization")
	}

	// source-assert: 3
	if S3LocalName("..bashrc") != "__bashrc" {
		t.Fatal("dotfile neutralization")
	}

	// source-assert: 4
	if S3LocalName("...") != "download" {
		t.Fatal("dotfile neutralization")
	}

	// source-assert: 5
	if S3LocalName("../") != "download" {
		t.Fatal("dotfile neutralization")
	}

	// source-assert: 6
	if S3LocalName("../../.ssh/authorized_keys") != "authorized_keys" {
		t.Fatal("dotfile neutralization")
	}

	// source-assert: 7
	if S3LocalName("a/../../.zshrc") != "_zshrc" {
		t.Fatal("dotfile neutralization")
	}

	// source-assert: 8
	if S3LocalName("..\\..\\x.plist") != "____x.plist" {
		t.Fatal("dotfile neutralization")
	}

}

// Original source: crates/otto-aws/src/s3_download.rs::dest_dir_refuses_system_library_and_hidden_dirs; source case SHA256 9bd450f52c95ac024526aa047a559bb7de84585184cb36353fe55cb9f44aad92.
func TestOriginalAWSCase085(t *testing.T) {
	home := "/Users/me"
	for _, ok := range []string{"/Users/me", "/Users/me/Downloads", "/Users/me/work/data", "/Volumes/Backup", "/Volumes/Backup/s3"} {
		// source-assert: 1
		if !S3DestinationAllowed(ok, home) {
			t.Fatal("allowed destination")
		}
	}
	for _, bad := range []string{"/", "/etc", "/usr/local/bin", "/Library/LaunchDaemons", "/private/etc", "/System", "/Users/other", "/Users/me/Library/LaunchAgents", "/Users/me/library/LaunchAgents", "/Users/me/.ssh", "/Users/me/.config/fish", "/Users/me/work/.git/hooks", "/Volumes", "/Volumes/Backup/.hidden"} {
		// source-assert: 2
		if S3DestinationAllowed(bad, home) {
			t.Fatal("forbidden destination")
		}
	}

}

// Original source: crates/otto-aws/src/s3_download.rs::resolve_dest_dir_rejects_missing_and_relative; source case SHA256 cd69e53c44b4d75968e4ec5c7c7558d84181877913ee93b9dd346b9205c09bab.
func TestOriginalAWSCase086(t *testing.T) {
	destError := func(path, home string) error { _, e := resolveS3Destination(path, home); return e }
	home := t.TempDir()

	// source-assert: 1
	if destError("relative/dir", home) == nil {
		t.Fatal("relative destination")
	}

	// source-assert: 2
	if destError("/definitely/not/here/otto", home) == nil {
		t.Fatal("missing destination")
	}
	_, e := resolveS3Destination("/etc", home)
	var typed core.Error

	// source-assert: 3
	if !errors.As(e, &typed) || typed.Kind != core.Forbidden {
		t.Fatal("system destination classification")
	}

}

// Original source: crates/otto-aws/src/s3_download.rs::place_no_overwrite_keeps_an_existing_file; source case SHA256 927d071e0f09ec9694da6ec2ba169a0f2a01d960fcaac0b071452d5a82832ba0.
func TestOriginalAWSCase087(t *testing.T) {
	d := t.TempDir()
	part := filepath.Join(d, "a.csv.x.otto-part")
	if e := os.WriteFile(part, []byte("new"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(d, "a.csv"), []byte("old"), 0600); e != nil {
		t.Fatal(e)
	}
	got, e := placeS3NoOverwrite(part, filepath.Join(d, "a.csv"), d, "a.csv")
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 1
	if got != filepath.Join(d, "a (1).csv") {
		t.Fatal("numbered destination")
	}
	old, e := os.ReadFile(filepath.Join(d, "a.csv"))
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 2
	if string(old) != "old" {
		t.Fatal("preserved destination bytes")
	}
	fresh, e := os.ReadFile(got)
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 3
	if string(fresh) != "new" {
		t.Fatal("placed bytes")
	}

}

// Original source: crates/otto-aws/src/s3_download.rs::free_path_never_overwrites; source case SHA256 fdd37d7b02c1879ffe3363228ca8d0f888ea35419d5e8ced3b4cfb718b353d16.
func TestOriginalAWSCase088(t *testing.T) {
	d := t.TempDir()
	get := func(name string) string {
		t.Helper()
		p, e := freeS3Path(d, name)
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	put := func(name string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(d, name), []byte("x"), 0600); e != nil {
			t.Fatal(e)
		}
	}

	// source-assert: 1
	if get("a.csv") != filepath.Join(d, "a.csv") {
		t.Fatal("initial free path")
	}
	put("a.csv")

	// source-assert: 2
	if get("a.csv") != filepath.Join(d, "a (1).csv") {
		t.Fatal("first numbered path")
	}
	put("a (1).csv")

	// source-assert: 3
	if get("a.csv") != filepath.Join(d, "a (2).csv") {
		t.Fatal("second numbered path")
	}
	put("noext")

	// source-assert: 4
	if get("noext") != filepath.Join(d, "noext (1)") {
		t.Fatal("extensionless numbered path")
	}

}

// Original source: crates/otto-aws/src/s3_download.rs::unknown_job_is_not_found_and_scoped_to_account; source case SHA256 3c48f34a9434455e7e8555b0b5ad2e75d47f73d0a98add313aa205df6a0df2ac.
func TestOriginalAWSCase089(t *testing.T) {
	s, _, _, _ := serviceFixture(t)
	_, e := s.S3DownloadStatus("acct", "nope")

	// source-assert: 1
	if e == nil {
		t.Fatal("unknown job visible")
	}

}
