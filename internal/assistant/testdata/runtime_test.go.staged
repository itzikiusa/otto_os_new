package assistant

import (
	"context"
	"otto/internal/memory"
	"testing"
)

func TestRuntimeComposesSameActualAuthoritiesAndJoinsOwnedSchedulers(t *testing.T) {
	tools, threads, _, engine, _, policy := toolsFixture(t)
	home := t.TempDir()
	runtime, e := NewRuntime(context.Background(), RuntimeOptions{Threads: threads.o, Memory: tools.memories.facts, Engine: engine, Policy: policy, Home: &home})
	if e != nil {
		t.Fatal(e)
	}
	if runtime.Store() != threads.o.Store || runtime.Manager() != threads.o.Manager || runtime.Memories().facts != tools.memories.facts || runtime.Home() != home {
		t.Fatal("mixed runtime authorities")
	}
	if e = runtime.Start(); e != nil {
		t.Fatal(e)
	}
	if e = runtime.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e = runtime.Start(); e == nil {
		t.Fatal("closed runtime restarted")
	}
	if runtime.Engine() != engine {
		t.Fatal("borrowed engine replaced")
	}
}
func TestRuntimeRejectsMixedMemoryAndPolicyBeforeStartingWork(t *testing.T) {
	tools, threads, _, engine, _, policy := toolsFixture(t)
	_, _, other, _, _ := threadsFixture(t)
	facts, e := memory.New(other)
	if e != nil {
		t.Fatal(e)
	}
	defer facts.Close()
	home := t.TempDir()
	options := RuntimeOptions{Threads: threads.o, Memory: facts, Engine: engine, Policy: policy, Home: &home}
	if _, e = NewRuntime(context.Background(), options); e == nil {
		t.Fatal("mixed store accepted")
	}
	options.Memory = tools.memories.facts
	options.Policy = nil
	if _, e = NewRuntime(context.Background(), options); e == nil {
		t.Fatal("missing actual policy accepted")
	}
	options.Policy = policy
	options.Home = nil
	if _, e = NewRuntime(context.Background(), options); e == nil {
		t.Fatal("ambient HOME fallback")
	}
}
