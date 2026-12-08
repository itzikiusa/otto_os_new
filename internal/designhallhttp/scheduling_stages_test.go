package designhallhttp

import (
	"context"
	"encoding/json"
	"otto/internal/designhall"
	"otto/internal/serdejson"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Phase evidence for the original R4 scheduler budget. All work remains the
// actual parser/service; no phase is substituted or counted as publication.
func TestFourMiBPhaseEvidence(t *testing.T) {
	old := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(old)
	f := setup(t)
	id, _ := created(t, f, "Phase fixture", "<p>0</p>")
	blob := strings.Repeat("x", 4*1024*1024)
	input, _ := json.Marshal(map[string]string{"content": "<div>" + blob + "</div>"})
	var b body
	var content *string
	var data []byte
	measure := func(name string, fn func()) {
		ready := make(chan struct{})
		stop := make(chan struct{})
		done := make(chan time.Duration, 1)
		go func() {
			ticker := time.NewTicker(time.Millisecond)
			defer ticker.Stop()
			<-ticker.C
			last := time.Now()
			max := time.Duration(0)
			close(ready)
			for {
				select {
				case <-stop:
					done <- max
					return
				case <-ticker.C:
					now := time.Now()
					lag := now.Sub(last) - time.Millisecond
					if lag > max {
						max = lag
					}
					last = now
				}
			}
		}()
		<-ready
		start := time.Now()
		fn()
		elapsed := time.Since(start)
		time.Sleep(2 * time.Millisecond)
		close(stop)
		lag := <-done
		t.Logf("%s elapsed=%s maxlag=%s", name, elapsed, lag)
	}
	measure("typed parse", func() {
		var e *serdejson.Error
		b, e = serdejson.Parse(input, contentSchema)
		if e != nil {
			t.Fatal(e)
		}
	})
	measure("string field decode", func() { content = str(b, "content") })
	measure("content bytes", func() {
		var e error
		data, e = designhall.DecodeContent(content, nil)
		if e != nil {
			t.Fatal(e)
		}
	})
	measure("publication", func() {
		ar, e := f.service.Store().RequireArtifact(context.Background(), id)
		if e != nil {
			t.Fatal(e)
		}
		_, e = f.service.CommitBytes(context.Background(), ar, data, designhall.SaveOptions{Kind: "autosave", Author: designhall.UserAuthor(f.users["editor"]), Validate: true, Change: "content"})
		if e != nil {
			t.Fatal(e)
		}
	})
}
