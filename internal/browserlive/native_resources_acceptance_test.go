//go:build browser_live_acceptance

package browserlive

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"
)

// Mirrors the source twelve-round resource workload without dropping the 2s
// pauses, input assertions, exact guard failure count or frame progress checks.
func TestNativeChromiumResourceBurstsKeepNavigationAndFramesLive(t *testing.T) {
	binary := nativeAcceptanceBinary(t)
	root := t.TempDir()
	proxy, e := StartGuardProxy(context.Background(), nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { nativeCloseProxy(t, proxy) })
	forbidden, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer forbidden.Close()
	forbiddenPort := forbidden.Addr().(*net.TCPAddr).Port
	process := nativeStartProcess(t, binary, root, proxy)
	session := nativeCreateSession(t, process, root, "resource-probe")
	observer := nativeObserveNetwork(t, session)
	viewer := nativeAttachViewer(t, session)
	nativeEvaluate(t, session, "document.body.innerHTML='<h1>Chromium resource probe</h1><input id=entry><main></main>'; true")
	var expectedBlocked uint64
	observations := make([]map[string]any, 0, 12)
	for round := 0; round < 12; round++ {
		n := []int{1, 32, 128}[round%3]
		started := time.Now()
		nativeEvaluate(t, session, "document.querySelector('input').value=''; document.querySelector('input').focus(); true")
		input := fmt.Sprintf("input-%d", round)
		if e = session.DispatchInput(context.Background(), ClientMsg{Type: "text", Text: input}); e != nil {
			t.Fatal(e)
		}
		if value := nativeEvaluate(t, session, "document.querySelector('input').value"); value != input {
			t.Fatal(value, input)
		}
		expression := fmt.Sprintf(`(async () => {
    const host=document.querySelector('main'); host.replaceChildren();
    const images=Array.from({length:%d}, (_,i) => {
      const image=new Image(24,24);
      image.src='data:image/svg+xml,'+encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24"><rect width="24" height="24" fill="'+(i%%2?'blue':'green')+'"/></svg>');
      host.append(image); return image.decode();
    });
    await Promise.all(images);
    const failed=await Promise.all(Array.from({length:%d}, (_,i) => fetch('http://127.0.0.1:%d/blocked/%d/'+i).then(()=>false,()=>true)));
    for(let i=0;i<8;i++) history.pushState(null,'','#round-%d-'+i);
    document.title='round-%d';
    document.body.style.backgroundColor=%d%%2?'white':'silver';
    return {images:host.children.length,failed:failed.filter(Boolean).length,hash:location.hash};
  })()`, n, n, forbiddenPort, round, round, round, round)
		value := nativeEvaluate(t, session, expression)
		result, ok := value.(map[string]any)
		if !ok {
			t.Fatal(value)
		}
		if result["images"] != float64(n) || result["failed"] != float64(n) || result["hash"] != fmt.Sprintf("#round-%d-7", round) {
			t.Fatal(result, n)
		}
		expectedBlocked += uint64(n)
		nativeWait(t, 5*time.Second, 10*time.Millisecond, func() bool { return observer.blocked.Load() >= expectedBlocked }, "all requests must fail specifically through the guard")
		before := viewer.frames.Load()
		nativeEvaluate(t, session, fmt.Sprintf("document.querySelector('h1').textContent='paint %d'; true", round))
		nativeWait(t, 5*time.Second, 10*time.Millisecond, func() bool { return viewer.frames.Load() != before }, "viewer must still receive and acknowledge new frames")
		if !session.IsLive() {
			t.Fatal("session stopped after resource burst")
		}
		if process.Conn.IsClosed() {
			t.Fatal("CDP pipe closed after resource burst")
		}
		if session.ViewerCount() != 1 {
			t.Fatal(session.ViewerCount())
		}
		observations = append(observations, map[string]any{"round": round, "resources": n, "elapsed_ms": float64(time.Since(started)) / float64(time.Millisecond), "blocked_total": observer.blocked.Load(), "frames_total": viewer.frames.Load()})
		time.Sleep(2 * time.Second)
	}
	if tcp, ok := forbidden.(*net.TCPListener); ok {
		_ = tcp.SetDeadline(time.Now().Add(100 * time.Millisecond))
	}
	if connection, e := forbidden.Accept(); e == nil {
		connection.Close()
		t.Fatal("guard contacted forbidden listener")
	} else {
		var timeout net.Error
		if !errors.As(e, &timeout) || !timeout.Timeout() {
			t.Fatal("forbidden accept failed before100ms timeout", e)
		}
	}
	screenshot, e := session.Screenshot(context.Background(), DefaultScreenshotRequest())
	if e != nil {
		t.Fatal(e)
	}
	if len(screenshot.Bytes) <= 100 {
		t.Fatal("empty Chromium screenshot", len(screenshot.Bytes))
	}
	nativeCloseSession(t, session)
	if process.SessionCount() != 0 {
		t.Fatal("session target remained registered")
	}
	viewer.Join(t)
	observer.Close()
	nativeStopProcess(t, process)
	t.Logf("CHROME_RESULT observations=%v blocked=%d frames=%d screenshot_bytes=%d closed=true", observations, observer.blocked.Load(), viewer.frames.Load(), len(screenshot.Bytes))
}
