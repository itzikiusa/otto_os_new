package snips

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const redPNG = "iVBORw0KGgoAAAANSUhEUgAAADwAAAAoCAYAAACiu5n/AAAAS0lEQVR4nO3PQQ0AIBDAMIThXwVeQAbJro/913X2vpNavwe+cD3gesD1gOsB1wOuB1wPuB5wPeB6wPWA6wHXe+cRy1yXJ5HmAAAAAElFTkSuQmCC"

func pngFixture() []byte {
	b := []byte{137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 13, 'I', 'H', 'D', 'R', 0, 0, 0, 60, 0, 0, 0, 40}
	return b
}
func TestSourcePNGHeaderOnlyAndIDGuards(t *testing.T) {
	if w, h, ok := Dimensions(pngFixture()); !ok || w != 60 || h != 40 {
		t.Fatal(w, h, ok)
	}
	for _, b := range [][]byte{nil, []byte("jpeg"), append([]byte(nil), pngFixture()[:20]...)} {
		if _, _, ok := Dimensions(b); ok {
			t.Fatal(b)
		}
	}
	for _, id := range []string{"../../etc/passwd", "..%2Fetc", "a b", "short", strings.Repeat("x", 65)} {
		if ValidID(id) {
			t.Fatal(id)
		}
	}
	if !ValidID("0123456789abcdef") {
		t.Fatal("safe id rejected")
	}
}
func TestSourceFileStoreReadRecomputesPathsAnnotationCopyAndDelete(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, Options{LookupEnv: func(k string) (string, bool) {
		if k == "OTTO_E2E" {
			return " TRUE ", true
		}
		return "", false
	}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	snip, err := s.Upload(ctx, pngFixture())
	if err != nil {
		t.Fatal(err)
	}
	if snip.Width != 60 || snip.Height != 40 || snip.Source != "upload" || snip.HasAnnotated || !filepath.IsAbs(snip.Path) {
		t.Fatal(snip)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "snips", "clipboard-last.png"))
	if err != nil || string(raw) != string(pngFixture()) {
		t.Fatal(raw, err)
	}
	annotation := append(pngFixture(), 42)
	copied, err := s.Annotate(ctx, snip.ID, annotation)
	if err != nil || !copied {
		t.Fatal(copied, err)
	}
	listed, err := s.List(ctx)
	if err != nil || len(listed) != 1 || !listed[0].HasAnnotated {
		t.Fatal(listed, err)
	}
	if yes, err := s.Copy(ctx, snip.ID); !yes || err != nil {
		t.Fatal(yes, err)
	}
	raw, _ = os.ReadFile(filepath.Join(dir, "snips", "clipboard-last.png"))
	if string(raw) != string(annotation) {
		t.Fatal(raw)
	}
	if err = s.Delete(ctx, snip.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Load(ctx, snip.ID); err == nil {
		t.Fatal("deleted sidecar still live")
	}
}
func TestCaptureSourceSeamCancelPermissionAndSingleflight(t *testing.T) {
	dir := t.TempDir()
	fixture := filepath.Join(dir, "fixture.png")
	if err := os.WriteFile(fixture, pngFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	script := "cp '" + fixture + "' \"$1\""
	s, err := New(dir, Options{LookupEnv: func(k string) (string, bool) {
		if k == "OTTO_E2E" {
			return "1", true
		}
		if k == "OTTO_SNIP_CAPTURE_CMD" {
			return script, true
		}
		return "", false
	}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.Capture(context.Background())
	if err != nil || out.Cancelled || out.Snip == nil || out.Snip.Source != "capture" {
		t.Fatal(out, err)
	}
	script = "exit 1"
	out, err = s.Capture(context.Background())
	if err != nil || !out.Cancelled || out.Snip != nil {
		t.Fatal(out, err)
	}
	script = "echo permission denied >&2; exit 1"
	if _, err = s.Capture(context.Background()); err == nil || !strings.Contains(err.Error(), "Grant Screen Recording") {
		t.Fatal(err)
	}
	s.captureActive.Store(true)
	if _, err = s.Capture(context.Background()); err == nil || !strings.Contains(err.Error(), "already in progress") {
		t.Fatal(err)
	}
	s.captureActive.Store(false)
	pending, _ := filepath.Glob(filepath.Join(dir, "snips", "*.pending.png"))
	if len(pending) != 0 {
		t.Fatal(pending)
	}
}
func TestPruneKeepsRecentAnnotationAndReapsOldScratch(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	s, _ := New(dir, Options{Now: func() time.Time { return now }, LookupEnv: func(string) (string, bool) { return "1", true }})
	a, _ := s.Upload(context.Background(), pngFixture())
	path := filepath.Join(dir, "snips", a.ID+".json")
	raw, _ := os.ReadFile(path)
	raw = []byte(strings.Replace(string(raw), a.CreatedAt, now.Add(-15*24*time.Hour).Format(time.RFC3339Nano), 1))
	_ = os.WriteFile(path, raw, 0600)
	_, _ = s.Annotate(context.Background(), a.ID, pngFixture())
	s.lastPrune.Store(0)
	_, _ = s.Upload(context.Background(), pngFixture())
	if _, err := s.Load(context.Background(), a.ID); err != nil {
		t.Fatal(err)
	}
	stale := now.Add(-15 * 24 * time.Hour)
	_ = os.Chtimes(filepath.Join(dir, "snips", a.ID+".annotated.png"), stale, stale)
	scratch := filepath.Join(dir, "snips", "capture-owned.pending.png")
	_ = os.WriteFile(scratch, []byte("scratch"), 0600)
	_ = os.Chtimes(scratch, stale, stale)
	s.lastPrune.Store(0)
	_, _ = s.Upload(context.Background(), pngFixture())
	if _, err := s.Load(context.Background(), a.ID); err == nil {
		t.Fatal("old snip retained")
	}
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
func TestSourceLegacyBase64Envelope(t *testing.T) {
	data := base64.StdEncoding.EncodeToString(pngFixture())
	b, err := BodyPNG("application/json", []byte(`{"data_b64":"`+data+`","filename":"ignored.png"}`))
	if err != nil || string(b) != string(pngFixture()) {
		t.Fatal(err)
	}
}

func TestSourceSidecarDefaultsComputedFilesystemAndHeaderCaps(t *testing.T) {
	dir := t.TempDir()
	s, _ := New(dir, Options{LookupEnv: func(string) (string, bool) { return "1", true }})
	ctx := context.Background()
	item, err := s.Upload(ctx, pngFixture())
	if err != nil {
		t.Fatal(err)
	}
	meta := filepath.Join(dir, "snips", item.ID+".json")
	raw := `{"id":"` + item.ID + `","created_at":"2020-01-01T00:00:00+00:00","width":60,"height":40,"source":"upload","has_annotated":true,"path":"/wrong/moved/profile.png"}`
	_ = os.WriteFile(meta, []byte(raw), 0600)
	got, err := s.Load(ctx, item.ID)
	if err != nil || got.HasAnnotated || got.Path != item.Path {
		t.Fatal(got, err)
	}
	_ = os.WriteFile(meta, []byte(`{"id":"`+item.ID+`","created_at":"2020-01-01T00:00:00+00:00","width":60,"height":40,"source":"upload"}`), 0600)
	if _, err = s.Load(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	large := make([]byte, MaxRawBytes+1)
	copy(large, pngFixture())
	if _, err = ValidatePNG(large); err == nil || err.Error() != "invalid: image exceeds 25 MB cap" {
		t.Fatal(err)
	}
	if _, err = BodyPNG("Image/PNG", pngFixture()); err == nil || !strings.Contains(err.Error(), "expected image/png or {data_b64} JSON") {
		t.Fatal(err)
	}
	if _, err = BodyPNG("application/json", []byte(`{"data_b64":"!"}`)); err == nil || err.Error() != "invalid: invalid base64: Invalid symbol 33, offset 0." {
		t.Fatal(err)
	}
}
func TestSourceTimestampAutoSiPrecision(t *testing.T) {
	for _, ns := range []int{0, 100000000, 123400000, 123456789} {
		clock := time.Date(2026, 10, 23, 12, 0, 0, ns, time.UTC)
		s, _ := New(t.TempDir(), Options{Now: func() time.Time { return clock }, LookupEnv: func(string) (string, bool) { return "1", true }})
		item, err := s.Upload(context.Background(), pngFixture())
		if err != nil {
			t.Fatal(err)
		}
		want := map[int]string{0: "2026-10-23T12:00:00+00:00", 100000000: "2026-10-23T12:00:00.100+00:00", 123400000: "2026-10-23T12:00:00.123400+00:00", 123456789: "2026-10-23T12:00:00.123456789+00:00"}[ns]
		if item.CreatedAt != want {
			t.Fatalf("got %s want %s", item.CreatedAt, want)
		}
	}
}
