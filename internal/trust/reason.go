package trust

import (
	"fmt"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
)

// Reason keys name the rule that set a chat's automatic tier. Labels have their own keys,
// ReasonAdmin and ReasonAgent, which the caller uses instead when a label exists.
const (
	ReasonSaved        = "dm.saved"      // known
	ReasonReplied      = "dm.replied"    // real
	ReasonNone         = "dm.none"       // unknown
	ReasonGroupCreated = "group.created" // real
	ReasonGroupPosted  = "group.posted"  // real
	ReasonGroupNone    = "group.none"    // unknown
	ReasonAdmin        = "admin"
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

// Warnings are the admin-facing cautions for a chat at tier t, most important first:
// a foreign unsaved number at real or above, many groups in common at unknown or below, and
// (when f carries it) a link in the first message at real or below. f.CommonGroups and
// f.FirstMessageText count only if set.
func Warnings(f model.Facts, t model.Tier) []string {
	if f.IsGroup {
		return nil
	}
	var w []string
	if cc, own := callingCode(f.Phone), callingCode(f.AdminPhone); !f.Saved && t >= model.TierReal && cc != "" && own != "" && cc != own {
		w = append(w, fmt.Sprintf("Foreign number +%s (yours +%s)", cc, own))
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

// CountryCode returns the calling code of a phone number in digits ("44"), or "".
func CountryCode(phone string) string { return callingCode(phone) }
