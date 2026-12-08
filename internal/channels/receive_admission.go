package channels

import (
	"strings"
	"sync"
)

const BusyReply = "Otto is busy with earlier messages. This message was not started. Please send it again after the current work finishes."
const inboundTotal = 256
const inboundPerIntegration = 64
const inboundPerConversation = 8
const inboundNotices = 8
const inboundControls = 8

type inboundConversation struct {
	integration, chat, thread string
	hasThread                 bool
}

func inboundKey(integration, chat string, thread *string) inboundConversation {
	k := inboundConversation{integration: integration, chat: chat}
	if thread != nil {
		k.thread = *thread
		k.hasThread = true
	}
	return k
}

// InboundAdmission is shared explicitly across listeners and request-driven
// webhook ingress. It never queues an event or retains rejected identities.
// Every successful permit must be closed after its work/notice finishes.
type InboundAdmission struct {
	mu                       sync.Mutex
	total, notices, controls int
	integrations             map[string]int
	conversations            map[inboundConversation]int
}

func NewInboundAdmission() *InboundAdmission {
	return &InboundAdmission{integrations: make(map[string]int), conversations: make(map[inboundConversation]int)}
}

type AdmissionKind uint8

const (
	AdmissionWork AdmissionKind = iota
	AdmissionBusy
	AdmissionRetry
)

type Admission struct {
	Kind   AdmissionKind
	Work   *WorkPermit
	Notice *NoticePermit
}

func (a Admission) Close() {
	if a.Work != nil {
		a.Work.Close()
	}
	if a.Notice != nil {
		a.Notice.Close()
	}
}

type WorkPermit struct {
	once  sync.Once
	owner *InboundAdmission
	key   *inboundConversation
}
type NoticePermit struct {
	once  sync.Once
	owner *InboundAdmission
}

func (p *WorkPermit) Close() {
	if p == nil {
		return
	}
	p.once.Do(func() {
		a := p.owner
		a.mu.Lock()
		defer a.mu.Unlock()
		if p.key == nil {
			a.controls--
			return
		}
		k := *p.key
		a.total--
		a.integrations[k.integration]--
		if a.integrations[k.integration] == 0 {
			delete(a.integrations, k.integration)
		}
		a.conversations[k]--
		if a.conversations[k] == 0 {
			delete(a.conversations, k)
		}
	})
}
func (p *NoticePermit) Close() {
	if p == nil {
		return
	}
	p.once.Do(func() { a := p.owner; a.mu.Lock(); a.notices--; a.mu.Unlock() })
}
func isInboundControl(text string, edited bool) bool {
	if edited {
		return false
	}
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return false
	}
	switch fields[0] {
	case "/help", "/sessions", "/stop", "/new", "/restart", "/who":
		return true
	}
	return false
}
func (a *InboundAdmission) busyLocked() Admission {
	if a.notices < inboundNotices {
		a.notices++
		return Admission{Kind: AdmissionBusy, Notice: &NoticePermit{owner: a}}
	}
	return Admission{Kind: AdmissionRetry}
}
func (a *InboundAdmission) AdmitChat(integration, chat string, thread *string, text string, edited bool) Admission {
	if !isInboundControl(text, edited) {
		return a.Admit(integration, chat, thread)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.controls < inboundControls {
		a.controls++
		return Admission{Kind: AdmissionWork, Work: &WorkPermit{owner: a}}
	}
	return a.busyLocked()
}
func (a *InboundAdmission) Admit(integration, chat string, thread *string) Admission {
	a.mu.Lock()
	defer a.mu.Unlock()
	k := inboundKey(integration, chat, thread)
	if a.total < inboundTotal && a.integrations[integration] < inboundPerIntegration && a.conversations[k] < inboundPerConversation {
		// Permit zero-value construction as Rust Default does.
		if a.integrations == nil {
			a.integrations = make(map[string]int)
		}
		if a.conversations == nil {
			a.conversations = make(map[inboundConversation]int)
		}
		a.total++
		a.integrations[integration]++
		a.conversations[k]++
		return Admission{Kind: AdmissionWork, Work: &WorkPermit{owner: a, key: &k}}
	}
	return a.busyLocked()
}
