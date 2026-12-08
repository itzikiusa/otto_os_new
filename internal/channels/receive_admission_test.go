package channels

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

func holdAdmission(t *testing.T, a *InboundAdmission, integration, chat string) Admission {
	t.Helper()
	r := a.Admit(integration, chat, nil)
	if r.Kind != AdmissionWork {
		t.Fatal("capacity available", r.Kind)
	}
	return r
}
func TestSourceInboundInjectedHandlesShareLimitsAndFixturesAreIsolated(t *testing.T) {
	a := NewInboundAdmission()
	shared := a
	unrelated := NewInboundAdmission()
	var held []Admission
	for i := 0; i < 8; i++ {
		held = append(held, holdAdmission(t, a, "same-integration", "chat"))
	}
	result := shared.Admit("same-integration", "chat", nil)
	if result.Kind != AdmissionBusy {
		t.Fatal(result.Kind)
	}
	result.Close()
	result = unrelated.Admit("same-integration", "chat", nil)
	if result.Kind != AdmissionWork {
		t.Fatal(result.Kind)
	}
	result.Close()
	for _, p := range held {
		p.Close()
	}
	result = shared.Admit("same-integration", "chat", nil)
	defer result.Close()
	if result.Kind != AdmissionWork {
		t.Fatal(result.Kind)
	}
}
func TestSourceInboundBacklogBoundedRejectionCapacityNeverBecomesWork(t *testing.T) {
	a := NewInboundAdmission()
	var work, notices []Admission
	for i := 0; i < 8; i++ {
		work = append(work, holdAdmission(t, a, "telegram:w", "chat"))
	}
	for i := 0; i < 8; i++ {
		r := a.Admit("telegram:w", "chat", nil)
		if r.Kind != AdmissionBusy {
			t.Fatal("full conversation must be rejected", r.Kind)
		}
		notices = append(notices, r)
	}
	if r := a.Admit("telegram:w", "chat", nil); r.Kind != AdmissionRetry {
		r.Close()
		t.Fatal(r.Kind)
	}
	r := a.Admit("telegram:w", "other", nil)
	if r.Kind != AdmissionWork {
		t.Fatal(r.Kind)
	}
	r.Close()
	for _, p := range notices {
		p.Close()
	}
	for _, p := range work {
		p.Close()
	}
	if len(a.conversations) != 0 {
		t.Fatal(a.conversations)
	}
	r = a.Admit("telegram:w", "chat", nil)
	defer r.Close()
	if r.Kind != AdmissionWork {
		t.Fatal(r.Kind)
	}
}
func TestSourceInboundStoppingFullConversationUsesBoundedReservedCapacity(t *testing.T) {
	a := NewInboundAdmission()
	var held, controls []Admission
	for i := 0; i < 8; i++ {
		held = append(held, holdAdmission(t, a, "slack:w", "chat"))
	}
	for _, v := range []struct {
		text   string
		edited bool
	}{{"ordinary text", false}, {"/stop", true}, {"/unknown", false}} {
		r := a.AdmitChat("slack:w", "chat", nil, v.text, v.edited)
		if r.Kind != AdmissionBusy {
			t.Fatal(v, r.Kind)
		}
		r.Close()
	}
	for i := 0; i < 8; i++ {
		r := a.AdmitChat("slack:w", "chat", nil, "/stop", false)
		if r.Kind != AdmissionWork {
			t.Fatal("stop needs reserved capacity", r.Kind)
		}
		controls = append(controls, r)
	}
	r := a.AdmitChat("slack:w", "chat", nil, "/stop", false)
	if r.Kind != AdmissionBusy {
		t.Fatal(r.Kind)
	}
	r.Close()
	for _, p := range controls {
		p.Close()
	}
	for _, p := range held {
		p.Close()
	}
	if a.controls != 0 {
		t.Fatal(a.controls)
	}
}
func TestSourceInboundCanceledWorkReleasesCapacityAndIdentityCounts(t *testing.T) {
	a := NewInboundAdmission()
	r := holdAdmission(t, a, "slack:w", "chat")
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); defer r.Close(); <-ctx.Done() }()
	cancel()
	wg.Wait()
	if a.total != 0 || len(a.integrations) != 0 || len(a.conversations) != 0 {
		t.Fatal(a.total, a.integrations, a.conversations)
	}
	r.Close()
	if a.total != 0 {
		t.Fatal("duplicate close decremented capacity")
	}
}
func TestSourceInboundManyConversationsShareIntegrationAndGlobalLimits(t *testing.T) {
	a := NewInboundAdmission()
	var held []Admission
	for integration := 0; integration < 4; integration++ {
		for chat := 0; chat < 64; chat++ {
			held = append(held, holdAdmission(t, a, fmt.Sprint(integration), fmt.Sprint(chat)))
		}
		r := a.Admit(fmt.Sprint(integration), "overflow", nil)
		if r.Kind != AdmissionBusy {
			t.Fatal(r.Kind)
		}
		r.Close()
	}
	if len(held) != 256 {
		t.Fatal(len(held))
	}
	for chat := 0; chat < 100000; chat++ {
		r := a.Admit("overflow", fmt.Sprint(chat), nil)
		if r.Kind != AdmissionBusy {
			t.Fatal(r.Kind)
		}
		r.Close()
	}
	if len(a.conversations) != 256 {
		t.Fatal(len(a.conversations))
	}
	r := a.Admit("new", "chat", nil)
	if r.Kind != AdmissionBusy {
		t.Fatal(r.Kind)
	}
	r.Close()
	for _, p := range held {
		p.Close()
	}
	if a.total != 0 || len(a.integrations) != 0 || len(a.conversations) != 0 {
		t.Fatal(a.total, a.integrations, a.conversations)
	}
}
func TestInboundThreadNoneDistinctFromEmptyAndControlASCIIExact(t *testing.T) {
	a := NewInboundAdmission()
	empty := ""
	var held []Admission
	for i := 0; i < 8; i++ {
		held = append(held, holdAdmission(t, a, "telegram:w", "chat"))
	}
	defer func() {
		for _, p := range held {
			p.Close()
		}
	}()
	r := a.Admit("telegram:w", "chat", &empty)
	defer r.Close()
	if r.Kind != AdmissionWork {
		t.Fatal("Some empty thread merged with None")
	}
	for _, text := range []string{"/help", " /sessions ignored", "/stop", "/new", "/restart", "/who"} {
		if !isInboundControl(text, false) || isInboundControl(text, true) {
			t.Fatal(text)
		}
	}
	for _, text := range []string{"/STOP", "/stop@bot", "", "/unknown"} {
		if isInboundControl(text, false) {
			t.Fatal(text)
		}
	}
}
