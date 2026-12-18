package trust

import (
	"fmt"
	"strings"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
)

// Reason keys name the rule that set a chat's automatic tier. Labels have their own keys,
// ReasonOwner and ReasonAgent, which the caller uses instead when a label exists.
const (
	ReasonSaved        = "dm.saved"      // known
	ReasonReplied      = "dm.replied"    // real
	ReasonNone         = "dm.none"       // unknown
	ReasonGroupCreated = "group.created" // real
	ReasonGroupPosted  = "group.posted"  // real
	ReasonGroupNone    = "group.none"    // unknown
	ReasonOwner        = "owner"
	ReasonAgent        = "agent"
)

// Reason returns the key of the DefaultTier rule that applies to f. It follows DefaultTier
// branch for branch; the test checks that the two agree.
func Reason(f model.Facts) string {
	if f.IsGroup {
		switch {
		case f.CreatedByMe:
			return ReasonGroupCreated
		case f.Replied:
			return ReasonGroupPosted
		}
		return ReasonGroupNone
	}
	switch {
	case f.Saved:
		return ReasonSaved
	case f.Replied:
		return ReasonReplied
	}
	return ReasonNone
}

// Warnings are the owner-facing cautions for a chat at tier t, most important first:
// a foreign unsaved number at real or above, a name that differs from the saved one at known
// or above, many groups in common at unknown or below, and (when f carries it) a link in the
// first message at real or below. f.CommonGroups and f.FirstMessageText count only if set.
func Warnings(f model.Facts, t model.Tier) []string {
	if f.IsGroup {
		return nil
	}
	var w []string
	if cc, own := callingCode(f.Phone), callingCode(f.OwnerPhone); !f.Saved && t >= model.TierReal && cc != "" && own != "" && cc != own {
		w = append(w, fmt.Sprintf("Foreign number +%s (yours +%s)", cc, own))
	}
	if t >= model.TierKnown && namesDiffer(f.SavedName, f.PushName) {
		w = append(w, "WhatsApp name differs from the saved name")
	}
	if t <= model.TierUnknown && f.CommonGroups >= 3 {
		w = append(w, fmt.Sprintf("%d groups in common", f.CommonGroups))
	}
	if t <= model.TierReal {
		links := linkRe.FindAllString(f.FirstMessageText, -1)
		short := false
		for _, l := range links {
			short = short || shorteners[linkHost(l)]
		}
		switch {
		case short:
			w = append(w, "Short link in the first message")
		case len(links) > 0:
			w = append(w, "Link in the first message")
		}
	}
	return w
}

// namesDiffer is true when both names are set and share no word ("Alice" and "Alice Example"
// share one, so a first-name push name doesn't warn).
func namesDiffer(saved, push string) bool {
	a, b := strings.Fields(strings.ToLower(saved)), strings.Fields(strings.ToLower(push))
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	for _, x := range a {
		for _, y := range b {
			if x == y {
				return false
			}
		}
	}
	return true
}

// CountryCode returns the calling code of a phone number in digits ("44"), or "".
func CountryCode(phone string) string { return callingCode(phone) }
