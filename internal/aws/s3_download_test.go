package aws

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSourceS3ManagedNamesDestinationsAndNoOverwrite(t *testing.T) {
	for _, tc := range [][2]string{{"logs/2024/app.log", "app.log"}, {"a/b/", "b"}, {"../..", "download"}, {"we\a ird\\na:me", "we irdname"}, {".zshenv", "_zshenv"}, {"..bashrc", "__bashrc"}, {"..\\..\\x.plist", "____x.plist"}} {
		if got := S3LocalName(tc[0]); got != tc[1] {
			t.Fatal(tc, got)
		}
	}
	name := S3LocalName(strings.Repeat("é", 400) + ".csv")
	if len(name) > 200 || !strings.HasSuffix(name, ".csv") {
		t.Fatal(name)
	}
	home := "/Users/me"
	for _, path := range []string{home, home + "/Downloads", "/Volumes/Backup", "/Volumes/Backup/s3"} {
		if !S3DestinationAllowed(path, home) {
			t.Fatal(path)
		}
	}
	for _, path := range []string{"/etc", home + "/Library/LaunchAgents", home + "/.ssh", home + "/work/.git/hooks", "/Volumes", "/Volumes/Backup/.hidden"} {
		if S3DestinationAllowed(path, home) {
			t.Fatal(path)
		}
	}
	dir := t.TempDir()
	part := filepath.Join(dir, "a.part")
	if e := os.WriteFile(part, []byte("new"), 0600); e != nil {
		t.Fatal(e)
	}
	target := filepath.Join(dir, "a.csv")
	if e := os.WriteFile(target, []byte("old"), 0600); e != nil {
		t.Fatal(e)
	}
	placed, e := placeS3NoOverwrite(part, target, dir, "a.csv")
	if e != nil || placed != filepath.Join(dir, "a (1).csv") {
		t.Fatal(placed, e)
	}
	raw, _ := os.ReadFile(target)
	if string(raw) != "old" {
		t.Fatal("existing file overwritten")
	}
}
func TestSourceS3ManagedDownloadJobsScopedAndCancelled(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	s.home = t.TempDir()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private")})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	bin, _ := s.binary()
	script := `#!/bin/sh
case "$1 $2" in
 "s3api head-object") printf '{"ContentLength":5}' ;;
 "s3 cp") printf hello ;;
esac
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	job, e := s.StartS3Download(ctx, row, "private-bucket", S3DownloadToRequest{Key: ".private.txt", LocalDir: s.home})
	if e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		job, e = s.S3DownloadStatus(a.ID, job.ID)
		if e != nil {
			t.Fatal(e)
		}
		if job.State != DownloadRunning {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if job.State != DownloadCompleted || job.Bytes != 5 || filepath.Base(job.LocalPath) != "_private.txt" {
		t.Fatal(job)
	}
	if _, e := s.S3DownloadStatus("other-account", job.ID); e == nil {
		t.Fatal("cross-account job exposed")
	}
	raw, e := os.ReadFile(job.LocalPath)
	if e != nil || string(raw) != "hello" {
		t.Fatal(string(raw), e)
	}
	script = strings.ReplaceAll(script, "printf hello", "printf hello; sleep 30")
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	job, e = s.StartS3Download(ctx, row, "private-bucket", S3DownloadToRequest{Key: "cancel.txt", LocalDir: s.home})
	if e != nil {
		t.Fatal(e)
	}
	job, e = s.CancelS3Download(a.ID, job.ID)
	if e != nil || job.State != DownloadCancelled {
		t.Fatal(job, e)
	}
	parts, _ := filepath.Glob(filepath.Join(s.home, "*.otto-part"))
	if len(parts) != 0 {
		t.Fatal("part retained", parts)
	}
}

func TestS3PartialCleanupRequiresCreatedInode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "part")
	if err := os.WriteFile(path, []byte("other job"), 0600); err != nil {
		t.Fatal(err)
	}
	unlinkOwnedS3Partial(path, nil)
	if raw, _ := os.ReadFile(path); string(raw) != "other job" {
		t.Fatal("unowned collision removed")
	}
	owned, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	unlinkOwnedS3Partial(path, owned)
	if raw, _ := os.ReadFile(path); string(raw) != "replacement" {
		t.Fatal("replacement inode removed")
	}
	current, _ := os.Stat(path)
	unlinkOwnedS3Partial(path, current)
	if _, err = os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("owned partial retained", err)
	}
}

func TestS3NoOverwriteWithoutHardlinks(t *testing.T) {
	dir := t.TempDir()
	part := filepath.Join(dir, "part")
	dest := filepath.Join(dir, "out")
	if err := os.WriteFile(part, []byte("download"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("user data"), 0600); err != nil {
		t.Fatal(err)
	}
	link := func(string, string) error { return syscall.EOPNOTSUPP }
	placed, err := placeS3NoOverwriteWithLink(part, dest, dir, "out", link)
	if err != nil || placed == dest {
		t.Fatal(placed, err)
	}
	if raw, _ := os.ReadFile(dest); string(raw) != "user data" {
		t.Fatal("fallback overwrote user data")
	}
	if raw, _ := os.ReadFile(placed); string(raw) != "download" {
		t.Fatal("fallback incomplete")
	}
}

func TestS3ConcurrentSameKeyCancelPreservesOtherJob(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	s.home = t.TempDir()
	a, err := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private")})
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.Repo.Get(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	bin, _ := s.binary()
	release := filepath.Join(s.home, "release")
	script := "#!/bin/sh\ncase \"$1 $2\" in\n 's3api head-object') printf '{\"ContentLength\":5}';;\n 's3 cp') printf hello; while [ ! -f '" + release + "' ]; do sleep 0.02; done;;\nesac\n"
	if err = os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	first, err := s.StartS3Download(ctx, row, "private-bucket", S3DownloadToRequest{Key: "same.txt", LocalDir: s.home})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.StartS3Download(ctx, row, "private-bucket", S3DownloadToRequest{Key: "same.txt", LocalDir: s.home})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.CancelS3Download(a.ID, first.ID); _, _ = s.CancelS3Download(a.ID, second.ID) })
	deadline := time.Now().Add(2 * time.Second)
	for {
		f, _ := s.S3DownloadStatus(a.ID, first.ID)
		q, _ := s.S3DownloadStatus(a.ID, second.ID)
		if f.Bytes == 5 && q.Bytes == 5 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("both jobs did not own separate partials", f, q)
		}
		time.Sleep(time.Millisecond)
	}
	parts, _ := filepath.Glob(filepath.Join(s.home, "*.otto-part"))
	if len(parts) != 2 {
		t.Fatal("partial collision", parts)
	}
	if job, err := s.CancelS3Download(a.ID, first.ID); err != nil || job.State != DownloadCancelled {
		t.Fatal(job, err)
	}
	parts, _ = filepath.Glob(filepath.Join(s.home, "*.otto-part"))
	if len(parts) != 1 {
		t.Fatal("cancel removed another job partial", parts)
	}
	if raw, _ := os.ReadFile(parts[0]); string(raw) != "hello" {
		t.Fatal("other job data damaged")
	}
	if err = os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for {
		job, err := s.S3DownloadStatus(a.ID, second.ID)
		if err != nil {
			t.Fatal(err)
		}
		if job.State != DownloadRunning {
			if job.State != DownloadCompleted || job.Bytes != 5 {
				t.Fatal(job)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("other job failed to finish", job)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAWSServiceCloseJoinsManagedDownloads(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	s.home = t.TempDir()
	a, err := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private")})
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.Repo.Get(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	bin, _ := s.binary()
	if err = os.WriteFile(bin, []byte("#!/bin/sh\ncase \"$1 $2\" in\n 's3api head-object') printf '{\"ContentLength\":5}';;\n 's3 cp') printf hello; exec sleep 30;;\nesac\n"), 0700); err != nil {
		t.Fatal(err)
	}
	job, err := s.StartS3Download(ctx, row, "private-bucket", S3DownloadToRequest{Key: "close.txt", LocalDir: s.home})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s.Close()
	job, err = s.S3DownloadStatus(a.ID, job.ID)
	if err != nil || job.State != DownloadCancelled {
		t.Fatal(job, err)
	}
	if parts, _ := filepath.Glob(filepath.Join(s.home, "*.otto-part")); len(parts) != 0 {
		t.Fatal("close left partial", parts)
	}
	if _, err = s.StartS3Download(ctx, row, "private-bucket", S3DownloadToRequest{Key: "after.txt", LocalDir: s.home}); err == nil {
		t.Fatal("closed service started new job")
	}
}
