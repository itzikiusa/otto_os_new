package browser

import (
	"otto/internal/orderedjson"
	"strings"
)

// Exact source format body; placeholders use the shared source JSON serializer.
const loginScriptTemplate = `(function(){var EXP = {host_js};var REQ_HTTPS = {https_js};var okSite = function(proto, h) {h = String(h || '').toLowerCase();if (h.charAt(h.length - 1) === '.') h = h.slice(0, -1);if (REQ_HTTPS && proto !== 'https:') return false;return h === EXP || (h.length > EXP.length + 1 && h.slice(-(EXP.length + 1)) === '.' + EXP) || ('www.' + h) === EXP;};if (!okSite(location.protocol, location.hostname)) return 'wrong-origin';var pwd = document.querySelector('input[type="password"]');if (!pwd) return 'no-password-field';var owner = pwd.closest('form');if (owner) {var act;try { act = new URL(owner.getAttribute('action') || location.href, location.href); }catch (e) { return 'wrong-form-action'; }if (!okSite(act.protocol, act.hostname)) return 'wrong-form-action';}var user = document.querySelector('input[type="email"]') || document.querySelector('input[autocomplete="username"]') || document.querySelector('input[type="text"]');if (user) {user.focus();user.value = {user_js};user.dispatchEvent(new Event('input', {bubbles: true}));user.dispatchEvent(new Event('change', {bubbles: true}));}pwd.focus();pwd.value = {pass_js};pwd.dispatchEvent(new Event('input', {bubbles: true}));pwd.dispatchEvent(new Event('change', {bubbles: true}));var form = pwd.closest('form');if (form) {if (typeof form.requestSubmit === 'function') form.requestSubmit();else form.submit();} else {var btn = document.querySelector('button[type="submit"]') || document.querySelector('input[type="submit"]');if (btn) btn.click();}return 'submitted';})()`

func fillAndSubmitExpression(username, password string, expected loginOrigin) string {
	user, _ := orderedjson.Marshal(username)
	pass, _ := orderedjson.Marshal(password)
	host, _ := orderedjson.Marshal(expected.host)
	https := "false"
	if expected.requireHTTPS {
		https = "true"
	}
	return strings.NewReplacer("{host_js}", string(host), "{https_js}", https, "{user_js}", string(user), "{pass_js}", string(pass)).Replace(loginScriptTemplate)
}
