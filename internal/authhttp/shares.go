package authhttp

import (
	"fmt"
	"net/http"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
)

func (h *Handler) shareLimited(w http.ResponseWriter, r *http.Request, extend bool) (ClientIdentity, bool) {
	client := h.o.ResolveClient(r)
	key := clientKey(client.IP)
	wait := h.share.locked(key)
	if wait == 0 && h.share.full(key) {
		wait = time.Minute
	}
	if wait > 0 {
		message := "too many failed code attempts; try again later"
		if extend {
			message = "too many share-extend attempts; try again later"
		}
		retry(w, 429, "too_many_requests", message, wait)
		return client, true
	}
	return client, false
}
func (h *Handler) verifyShare(w http.ResponseWriter, r *http.Request) {
	v, ok := decodeObject(w, r, []string{"token", "otp"}, nil)
	if !ok {
		return
	}
	client, limited := h.shareLimited(w, r, false)
	if limited {
		return
	}
	outcome, e := h.o.Tokens.VerifyShareOTPOutcome(r.Context(), mustString(v, "token"), mustString(v, "otp"))
	if e != nil {
		problem(w, e)
		return
	}
	if outcome == auth.OTPBusy {
		busy(w)
		return
	}
	ip := client.IP.String()
	if outcome != auth.OTPVerified {
		h.share.fail(clientKey(client.IP), 10, false)
		burned := outcome == auth.OTPBurned
		action := "share.verify.fail"
		if burned {
			action = "share.verify.burned"
		}
		h.o.Audit(r.Context(), AuditEntry{Action: action, IP: ptr(ip)})
		if burned {
			jsonResponse(w, 401, core.Problem{Code: "otp_burned", Message: "too many wrong codes — this code no longer works; request a new one"})
		} else {
			fail(w, core.Unauthorized, "")
		}
		return
	}
	h.share.clear(clientKey(client.IP))
	h.o.Audit(r.Context(), AuditEntry{Action: "share.verify", IP: ptr(ip)})
	jsonResponse(w, 200, map[string]bool{"verified": true})
}
func (h *Handler) extendShare(w http.ResponseWriter, r *http.Request) {
	v, ok := decodeObject(w, r, []string{"token"}, nil)
	if !ok {
		return
	}
	client, limited := h.shareLimited(w, r, true)
	if limited {
		return
	}
	token := mustString(v, "token")
	id, e := h.o.Tokens.ExtendableShareID(r.Context(), token)
	if e != nil {
		problem(w, e)
		return
	}
	if id == nil {
		h.share.fail(clientKey(client.IP), 10, false)
		fail(w, core.Invalid, "this share is not extendable (only email-OTP shares can be extended)")
		return
	}
	if !h.budget.take(*id) {
		retry(w, 429, "too_many_requests", "this share was extended 3 times in the last hour; try again later", time.Hour)
		return
	}
	extended, e := h.o.Tokens.ExtendShareOTP(r.Context(), token)
	if e != nil {
		h.budget.refund(*id)
		problem(w, e)
		return
	}
	if extended == nil {
		h.budget.refund(*id)
		fail(w, core.Invalid, "this share is not extendable (only email-OTP shares can be extended)")
		return
	}
	// Preserve the source's mutation-before-sender-lookup ordering. A failed send
	// refunds the hourly slot, but does not restore the previous OTP/verified_at.
	if h.o.Mailer == nil {
		h.budget.refund(*id)
		fail(w, core.Internal, "OTP sender adapter is not configured")
		return
	}
	if e = h.o.Mailer.SendOTP(r.Context(), extended.OwnerID, extended.RecipientEmail, extended.OTP); e != nil {
		h.budget.refund(*id)
		problem(w, e)
		return
	}
	h.o.Audit(r.Context(), AuditEntry{UserID: ptr(extended.OwnerID), Action: "share.extend", IP: ptr(client.IP.String())})
	jsonResponse(w, 200, map[string]bool{"ok": true})
}

// DeliveryFailure is available to SMTP adapters; the source response includes
// the locked recipient, never the OTP, bearer or app password.
func DeliveryFailure(recipient string, err error) error {
	return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("failed to re-email the access code to %s: %v", recipient, err)}
}
