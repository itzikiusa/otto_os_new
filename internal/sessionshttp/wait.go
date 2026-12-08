package sessionshttp

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/sessionmodel"
)

const MaxWaitSession = 25 * time.Second
const WaitSessionSafetyRecheck = 5 * time.Second

type waitQuery struct {
	status  *string
	timeout *uint64
}

func parseWait(w http.ResponseWriter, r *http.Request) (waitQuery, bool) {
	q := waitQuery{}
	seen := map[string]bool{}
	for _, entry := range strings.Split(r.URL.RawQuery, "&") {
		if entry == "" {
			continue
		}
		k, v, _ := strings.Cut(entry, "=")
		k, v = formDecode(k), formDecode(v)
		if k != "status" && k != "timeout_secs" {
			continue
		}
		if seen[k] {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+k+"`")
			return q, false
		}
		seen[k] = true
		if k == "status" {
			q.status = &v
		} else {
			n, e := strconv.ParseUint(strings.TrimPrefix(v, "+"), 10, 64)
			if e != nil || v == "" {
				msg := "invalid digit found in string"
				if v == "" {
					msg = "cannot parse integer from empty string"
				} else if e != nil && strings.Contains(e.Error(), "value out of range") {
					msg = "number too large to fit in target type"
				}
				queryError(w, k, msg)
				return q, false
			}
			q.timeout = &n
		}
	}
	return q, true
}
func asciiLower(v string) string {
	b := []byte(v)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func sessionChanged(e events.Event, id string) bool {
	switch e := e.(type) {
	case events.SessionStatus:
		return e.SessionID == id
	case events.SessionRemoved:
		return e.SessionID == id
	}
	return false
}
func (h *handler) wait(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	q, ok := parseWait(w, r)
	if !ok {
		return
	}
	// Subscribe before first read, so a transition racing that read is not lost.
	sub := h.o.Events.Subscribe()
	defer sub.Close()
	s, e := h.o.Manager.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	if e = h.o.Policy.Session(r.Context(), a, s); e != nil {
		problem(w, r, e)
		return
	}
	statuses := "idle,exited"
	if q.status != nil {
		statuses = *q.status
	}
	wanted := comma(asciiLower(statuses))
	if len(wanted) == 0 {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "status list is empty"})
		return
	}
	timeout := 20 * time.Second
	if q.timeout != nil {
		if *q.timeout >= 25 {
			timeout = MaxWaitSession
		} else {
			timeout = time.Duration(*q.timeout) * time.Second
		}
	}
	deadline := time.Now().Add(timeout)
	reply := func(s sessionmodel.Session, reached bool) {
		write(w, r, 200, struct {
			Session sessionmodel.Session `json:"session"`
			Reached bool                 `json:"reached"`
		}{s, reached})
	}
	for {
		for _, v := range wanted {
			if v == string(s.Status) {
				reply(s, true)
				return
			}
		}
		if !time.Now().Before(deadline) || h.o.Shutdown.Err() != nil {
			reply(s, false)
			return
		}
		wakeAt := time.Now().Add(WaitSessionSafetyRecheck)
		if deadline.Before(wakeAt) {
			wakeAt = deadline
		}
		ctx, cancel := context.WithDeadline(r.Context(), wakeAt)
		// Connect the actual daemon cancellation to the blocking bus receive.
		stop := context.AfterFunc(h.o.Shutdown, cancel)
		for {
			event, e := sub.Recv(ctx)
			if e != nil || sessionChanged(event, id) {
				break
			}
		}
		stop()
		cancel()
		if r.Context().Err() != nil {
			return
		}
		s, e = h.o.Manager.Get(r.Context(), id)
		if e != nil {
			problem(w, r, e)
			return
		}
	}
}
