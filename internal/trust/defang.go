package trust

import (
	"regexp"
	"strings"
	"unicode"
)

var (
	// envelopeTagRe matches anything that could read as an envelope tag, so a sender can't fake one.
	envelopeTagRe = regexp.MustCompile(`(?i)<(\s*/?\s*untrusted)`)
	httpRe        = regexp.MustCompile(`(?i)http`)
	// domainRe matches host names, bare (bit.ly/x) or inside URLs.
	domainRe = regexp.MustCompile(`(?i)\b(?:[a-z0-9-]+\.)+[a-z]{2,}\b`)
)

// defang makes untrusted text safe to quote: no fake envelope tags, no clickable links.
func defang(s string) string {
	s = envelopeTagRe.ReplaceAllString(s, "‹$1")
	s = httpRe.ReplaceAllString(s, "hxxp")
	s = strings.ReplaceAll(s, "://", "[://]")
	return domainRe.ReplaceAllStringFunc(s, func(d string) string {
		return strings.ReplaceAll(d, ".", "[.]")
	})
}

// cleanLine turns untrusted text (a name, a preview, a verdict) into one defanged line
// of at most max runes.
func cleanLine(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case unicode.In(r, unicode.Cc, unicode.Cf):
			return -1
		}
		return r
	}, s)
	s = defang(strings.Join(strings.Fields(s), " "))
	if r := []rune(s); len(r) > max {
		s = string(r[:max-1]) + "…"
	}
	return s
}
