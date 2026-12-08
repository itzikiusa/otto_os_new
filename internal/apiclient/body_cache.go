package apiclient

import (
	"otto/internal/core"
	"time"
)

type rawBody struct {
	id, wid, user string
	contentType   *string
	bytes         []byte
	at            time.Time
}

func (e *Executor) expireBodies(now time.Time) {
	kept := e.bodies[:0]
	for _, entry := range e.bodies {
		if now.Sub(entry.at) > 10*time.Minute {
			e.bodyBytes -= len(entry.bytes)
		} else {
			kept = append(kept, entry)
		}
	}
	e.bodies = kept
}
func (e *Executor) parkBody(wid, user string, ct *string, raw []byte) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now()
	e.expireBodies(now)
	if ct != nil {
		copy := *ct
		ct = &copy
	}
	id := core.NewID()
	e.bodies = append(e.bodies, rawBody{id: id, wid: wid, user: user, contentType: ct, bytes: raw, at: now})
	e.bodyBytes += len(raw)
	for e.bodyBytes > 128*1024*1024 && len(e.bodies) > 1 {
		e.bodyBytes -= len(e.bodies[0].bytes)
		e.bodies = e.bodies[1:]
	}
	return id
}
func (e *Executor) RawBody(wid, user, id string) ([]byte, *string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.expireBodies(time.Now())
	for _, entry := range e.bodies {
		if entry.id == id && entry.wid == wid && entry.user == user {
			var ct *string
			if entry.contentType != nil {
				copy := *entry.contentType
				ct = &copy
			}
			return append([]byte(nil), entry.bytes...), ct, nil
		}
	}
	return nil, nil, core.Error{Kind: core.NotFound, Detail: "response body"}
}
