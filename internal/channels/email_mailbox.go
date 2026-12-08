package channels

// Source-derived mailbox grammar: lettre0.11.23 RFC2822/RFC5336 parsers and
// email_address0.2.9 validation. Attribution and source hashes are recorded in
// third_party/. Comments and domain literals are intentionally unsupported by
// lettre's Mailbox parser even though its lower-level Address accepts literals.
import (
	"fmt"
	"golang.org/x/net/idna"
	"net/mail"
	"net/netip"
	"strings"
	"unicode"
)

type mailboxParser struct {
	s []rune
	i int
}

func (p *mailboxParser) fws() bool {
	any := false
	for p.i < len(p.s) && (p.s[p.i] == ' ' || p.s[p.i] == '\t') {
		p.i++
		any = true
	}
	return any
}
func mailAText(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("!#$%&'*+-/=?^_`{|}~", c) || c >= 128
}
func (p *mailboxParser) atom() (string, bool) {
	start := p.i
	p.fws()
	i := p.i
	for p.i < len(p.s) && mailAText(p.s[p.i]) {
		p.i++
	}
	if p.i == i {
		p.i = start
		return "", false
	}
	return string(p.s[i:p.i]), true
}
func (p *mailboxParser) dotAtom() (string, bool) {
	save := p.i
	p.fws()
	start := p.i
	for p.i < len(p.s) && mailAText(p.s[p.i]) {
		p.i++
	}
	if p.i == start {
		p.i = save
		return "", false
	}
	for p.i < len(p.s) && p.s[p.i] == '.' {
		dot := p.i
		p.i++
		i := p.i
		for p.i < len(p.s) && mailAText(p.s[p.i]) {
			p.i++
		}
		if p.i == i {
			p.i = dot
			break
		}
	}
	return string(p.s[start:p.i]), true
}
func mailText(c rune) bool { return c >= 1 && c <= 9 || c == 11 || c == 12 || c >= 14 && c <= 127 }
func mailQText(c rune) bool {
	return c >= 1 && c <= 8 || c == 11 || c == 12 || c >= 14 && c <= 31 || c == 127 || c == 33 || c >= 35 && c <= 91 || c >= 93 && c <= 126 || c >= 128
}
func (p *mailboxParser) quoted() (string, bool) {
	start := p.i
	if p.i >= len(p.s) || p.s[p.i] != '"' {
		return "", false
	}
	p.i++
	var b strings.Builder
	for {
		save := p.i
		space := p.fws()
		var c rune
		ok := false
		if p.i < len(p.s) {
			c = p.s[p.i]
			if c == '\\' && p.i+1 < len(p.s) && mailText(p.s[p.i+1]) {
				c = p.s[p.i+1]
				p.i += 2
				ok = true
			} else if mailQText(c) {
				p.i++
				ok = true
			}
		}
		if !ok {
			p.i = save
			break
		}
		if space {
			b.WriteRune(p.s[save])
		}
		b.WriteRune(c)
	}
	p.fws()
	if p.i >= len(p.s) || p.s[p.i] != '"' {
		p.i = start
		return "", false
	}
	p.i++
	return b.String(), true
}
func (p *mailboxParser) word() (string, bool) {
	if v, ok := p.quoted(); ok {
		return v, true
	}
	return p.atom()
}
func (p *mailboxParser) phrase() (string, bool) {
	start := p.i
	v, ok := p.word()
	if !ok {
		return "", false
	}
	var b strings.Builder
	b.WriteString(v)
	for {
		save := p.i
		space := p.fws()
		v, ok := p.word()
		if !ok && p.i < len(p.s) && p.s[p.i] == '.' {
			p.i++
			v = "."
			ok = true
		}
		if !ok {
			p.i = save
			break
		}
		if space {
			b.WriteByte(' ')
		}
		b.WriteString(v)
	}
	if p.i == start {
		return "", false
	}
	return b.String(), true
}
func (p *mailboxParser) obsWords(atom bool) (string, bool) {
	get := p.word
	if atom {
		get = p.atom
	}
	start := p.i
	v, ok := get()
	if !ok {
		return "", false
	}
	var b strings.Builder
	b.WriteString(v)
	for p.i < len(p.s) && p.s[p.i] == '.' {
		save := p.i
		p.i++
		v, ok = get()
		if !ok {
			p.i = save
			break
		}
		b.WriteByte('.')
		b.WriteString(v)
	}
	if p.i == start {
		return "", false
	}
	return b.String(), true
}
func (p *mailboxParser) local() (string, bool) {
	if v, ok := p.dotAtom(); ok {
		return v, true
	}
	if v, ok := p.quoted(); ok {
		return v, true
	}
	return p.obsWords(false)
}
func (p *mailboxParser) domain() (string, bool) {
	if v, ok := p.dotAtom(); ok {
		return v, true
	}
	return p.obsWords(true)
}
func (p *mailboxParser) addr() (string, string, bool) {
	start := p.i
	user, ok := p.local()
	if !ok || p.i >= len(p.s) || p.s[p.i] != '@' {
		p.i = start
		return "", "", false
	}
	p.i++
	domain, ok := p.domain()
	if !ok {
		p.i = start
		return "", "", false
	}
	return user, domain, true
}
func (p *mailboxParser) named() (string, string, string, bool) {
	start := p.i
	name, _ := p.phrase()
	p.fws()
	if p.i >= len(p.s) || p.s[p.i] != '<' {
		p.i = start
		return "", "", "", false
	}
	p.i++
	user, domain, ok := p.addr()
	if !ok || p.i >= len(p.s) || p.s[p.i] != '>' {
		p.i = start
		return "", "", "", false
	}
	p.i++
	p.fws()
	return name, user, domain, true
}
func validEmailAtom(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !(gfmAlphanumeric(c) || strings.ContainsRune("!#$%&'*+-/=?^_`{|}~", c)) {
			return false
		}
	}
	return true
}
func validEmailUser(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	if strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`) {
		if len(s) <= 2 {
			return false
		}
		s = s[1 : len(s)-1]
		for _, c := range s {
			if !(mailQText(c) || c == ' ' || c == '\t' || c == '\\') {
				return false
			}
		}
		return true
	}
	for _, s := range strings.Split(s, ".") {
		if !validEmailAtom(s) {
			return false
		}
	}
	return true
}
func validEmailDomain(s string) bool {
	if s == "" || len(s) > 254 {
		return false
	}
	for _, part := range strings.Split(s, ".") {
		r := []rune(part)
		if len(r) == 0 || len(part) > 63 || !gfmAlphanumeric(r[0]) || !gfmAlphanumeric(r[len(r)-1]) || !validEmailAtom(part) {
			return false
		}
	}
	return true
}

var sourceMailIDNA = idna.New(idna.MapForLookup(), idna.Transitional(false), idna.StrictDomainName(false), idna.VerifyDNSLength(false), idna.ValidateLabels(true), idna.CheckHyphens(false))

func parseSourceMailbox(raw string) (mail.Address, error) {
	p := mailboxParser{s: []rune(strings.TrimSpace(raw))}
	name, user, domain, ok := p.named()
	if !ok {
		user, domain, ok = p.addr()
	}
	if ok {
		for p.i < len(p.s) && unicode.IsSpace(p.s[p.i]) {
			p.i++
		}
	}
	if !ok || p.i != len(p.s) {
		return mail.Address{}, fmt.Errorf("Invalid input")
	}
	if !validEmailUser(user) {
		return mail.Address{}, fmt.Errorf("Invalid email user")
	}
	if !validEmailDomain(domain) {
		ip := strings.TrimSuffix(strings.TrimPrefix(domain, "["), "]")
		if _, e := netip.ParseAddr(ip); e != nil {
			ascii, e := sourceMailIDNA.ToASCII(domain)
			if e != nil || !validEmailDomain(ascii) {
				return mail.Address{}, fmt.Errorf("Invalid email domain")
			}
		}
	}
	return mail.Address{Name: name, Address: user + "@" + domain}, nil
}
