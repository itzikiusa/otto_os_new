package browserlive

import "errors"

var (
	ErrNotDriver   = errors.New("not driver")
	ErrAgentPaused = errors.New("agent paused")
)

// ControlLock is pure state. Its session supplies the mutex and state broadcast.
type ControlLock struct {
	holder       ControllerKind
	human        string
	agentWaiting bool
}

func (l *ControlLock) Kind() ControllerKind {
	if l.holder == "" {
		return ControllerNone
	}
	return l.holder
}
func (l *ControlLock) HumanUser() *string {
	if l.Kind() != ControllerHuman {
		return nil
	}
	s := l.human
	return &s
}
func (l *ControlLock) AgentWaiting() bool { return l.agentWaiting }
func (l *ControlLock) HumanInput(user string) (bool, error) {
	switch l.Kind() {
	case ControllerAgent:
		return false, ErrNotDriver
	case ControllerHuman:
		if l.human == user {
			return false, nil
		}
	}
	l.holder = ControllerHuman
	l.human = user
	return true, nil
}
func (l *ControlLock) TakeOver(user string) bool {
	if l.Kind() == ControllerHuman && l.human == user {
		return false
	}
	if l.Kind() == ControllerAgent {
		l.agentWaiting = true
	}
	l.holder = ControllerHuman
	l.human = user
	return true
}
func (l *ControlLock) HandBack() bool {
	if l.Kind() != ControllerHuman {
		return false
	}
	l.human = ""
	if l.agentWaiting {
		l.agentWaiting = false
		l.holder = ControllerAgent
	} else {
		l.holder = ControllerNone
	}
	return true
}
func (l *ControlLock) HumanLeft(user string) bool {
	if l.Kind() == ControllerHuman && l.human == user {
		return l.HandBack()
	}
	return false
}
func (l *ControlLock) AgentAcquire() (bool, error) {
	switch l.Kind() {
	case ControllerHuman:
		l.agentWaiting = true
		return false, ErrAgentPaused
	case ControllerAgent:
		return false, nil
	default:
		l.holder = ControllerAgent
		return true, nil
	}
}
func (l *ControlLock) AgentRelease() bool {
	l.agentWaiting = false
	if l.Kind() == ControllerAgent {
		l.holder = ControllerNone
		return true
	}
	return false
}
func (l *ControlLock) AgentDrives() bool { return l.Kind() == ControllerAgent }
