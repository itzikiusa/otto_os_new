package browserlive

import (
	"context"
	"testing"
	"time"
)

func TestRuntimeDefaultCatalogUsesVerifiedStableRelease(t *testing.T) {
	runtime := NewLiveRuntime(RuntimeOptions{DataDir: t.TempDir(), Platform: func() string { return "mac-arm64" }, LookupEnv: func(string) (string, bool) { return "", false }})
	defer runtime.Shutdown(context.Background())
	status := runtime.Status()
	if len(status.Builds) != 2 {
		t.Fatal(status.Builds)
	}
	for _, build := range status.Builds {
		if build.Version != "156.0.8078.47" || !build.SHA256Pinned || build.Installed || build.DownloadBytes <= 50_000_000 || build.DownloadBytes >= MaxInstallDownloadBytes {
			t.Fatal(build)
		}
	}
	empty := NewLiveRuntime(RuntimeOptions{DataDir: t.TempDir(), Catalog: []Pin{}, Platform: func() string { return "mac-arm64" }})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	defer empty.Shutdown(ctx)
	if len(empty.Status().Builds) != 0 {
		t.Fatal("explicit empty catalog was silently replaced")
	}
}
