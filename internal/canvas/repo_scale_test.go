//go:build canvas_scale

package canvas

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Source's ignored budget gate. Only the coordinator schedules this tag.
func TestSourceCanvasLargeSceneBudget(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx := context.Background()
	image := "data:image/png;base64," + strings.Repeat("B", 5*1024*1024)
	scene := newCanvasScene(t, f, imageDoc([][2]string{{"f1", image}}, "e"))
	started := time.Now()
	for i := 0; i < 30; i++ {
		doc := imageDoc([][2]string{{"f1", image}}, fmt.Sprintf("e%d", i))
		if _, err := f.repo.UpdateSummary(ctx, scene.ID, SceneUpdate{DocJSON: &doc}); err != nil {
			t.Fatal(err)
		}
		snapshot(t, f, scene.ID)
	}
	perSave := time.Since(started) / 30
	started = time.Now()
	list := versions(t, f, scene.ID)
	listed := time.Since(started)
	files := stats(t, f)
	t.Logf("5MiB scene save+snapshot=%s/op versions=%s fileStore=%d bytes", perSave, listed, files.Bytes)
	if len(list) != 30 || listed >= 100*time.Millisecond || perSave >= 300*time.Millisecond || files.Bytes >= 6*1024*1024 {
		t.Fatal(len(list), listed, perSave, files)
	}
}
