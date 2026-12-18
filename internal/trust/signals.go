package trust

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
)

func signals(f model.Facts, now time.Time) []string {
	var s []string
	if f.IsGroup {
		switch {
		case f.CreatedByMe:
			s = append(s, "you created this group")
		case f.Replied:
			s = append(s, "you posted in this group")
		default:
			s = append(s, "you never posted in this group")
		}
	} else {
		if f.Saved {
			s = append(s, "in contacts")
		} else {
			s = append(s, "not in contacts")
		}
		if f.Replied {
			s = append(s, "you replied before")
		} else {
			s = append(s, "you never replied")
		}
		switch f.CommonGroups {
		case 0:
			s = append(s, "no groups in common")
		case 1:
			s = append(s, "1 group in common")
		default:
			s = append(s, fmt.Sprintf("%d groups in common", f.CommonGroups))
		}
		if cc, own := callingCode(f.Phone), callingCode(f.OwnerPhone); cc != "" && own != "" && cc != own {
			s = append(s, fmt.Sprintf("foreign country code +%s (yours: +%s)", cc, own))
		}
		if f.SavedName != "" && f.PushName != "" && !strings.EqualFold(strings.TrimSpace(f.PushName), strings.TrimSpace(f.SavedName)) {
			s = append(s, "name differs from saved name")
		}
	}
	if !f.FirstSeen.IsZero() {
		switch d := int(now.Sub(f.FirstSeen).Hours() / 24); {
		case d < 1:
			s = append(s, "first seen less than a day ago")
		case d == 1:
			s = append(s, "first seen 1 day ago")
		default:
			s = append(s, fmt.Sprintf("first seen %d days ago", d))
		}
	}
	links := linkRe.FindAllString(f.FirstMessageText, -1)
	if len(links) > 0 {
		s = append(s, "first message has a link")
	}
	for _, l := range links {
		if shorteners[linkHost(l)] {
			s = append(s, "first message uses a URL shortener")
			break
		}
	}
	return s
}

// linkRe matches a URL with a scheme, a www. host, or a bare domain followed by a path (bit.ly/x).
var linkRe = regexp.MustCompile(`(?i)\bhttps?://\S+|\bwww\.\S+|\b(?:[a-z0-9-]+\.)+[a-z]{2,}/\S*`)

func linkHost(l string) string {
	l = strings.ToLower(l)
	if i := strings.Index(l, "://"); i >= 0 {
		l = l[i+3:]
	}
	if i := strings.IndexAny(l, "/?#:"); i >= 0 {
		l = l[:i]
	}
	return strings.TrimPrefix(l, "www.")
}

var shorteners = map[string]bool{
	"bit.ly": true, "tinyurl.com": true, "t.co": true, "goo.gl": true, "ow.ly": true, "is.gd": true,
	"buff.ly": true, "cutt.ly": true, "rebrand.ly": true, "shorturl.at": true, "rb.gy": true,
	"tiny.cc": true, "t.ly": true, "s.id": true, "v.gd": true, "lnkd.in": true,
}

// shortCodes are the ITU calling codes of 1 or 2 digits. The codes are prefix-free, and every
// other code (in zones 2–6 and 8–9) has 3 digits, so this table is enough to split a number.
var shortCodes = map[string]bool{
	"1": true, "7": true,
	"20": true, "27": true,
	"30": true, "31": true, "32": true, "33": true, "34": true, "36": true, "39": true,
	"40": true, "41": true, "43": true, "44": true, "45": true, "46": true, "47": true, "48": true, "49": true,
	"51": true, "52": true, "53": true, "54": true, "55": true, "56": true, "57": true, "58": true,
	"60": true, "61": true, "62": true, "63": true, "64": true, "65": true, "66": true,
	"81": true, "82": true, "84": true, "86": true,
	"90": true, "91": true, "92": true, "93": true, "94": true, "95": true, "98": true,
}

// callingCode returns the country calling code of an E.164 number (digits only), or "".
func callingCode(phone string) string {
	if len(phone) < 4 || phone[0] == '0' || strings.Trim(phone, "0123456789") != "" {
		return ""
	}
	for n := 1; n <= 2; n++ {
		if shortCodes[phone[:n]] {
			return phone[:n]
		}
	}
	return phone[:3]
}
