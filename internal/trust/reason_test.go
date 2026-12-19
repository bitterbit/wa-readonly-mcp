package trust

import (
	"fmt"
	"testing"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
)

// Every combination of the facts DefaultTier reads gets a reason whose tier is DefaultTier's.
func TestReasonAgreesWithDefaultTier(t *testing.T) {
	tierOf := map[string]model.Tier{
		ReasonSaved: model.TierKnown, ReasonReplied: model.TierReal, ReasonNone: model.TierUnknown,
		ReasonGroupCreated: model.TierReal, ReasonGroupPosted: model.TierReal, ReasonGroupNone: model.TierUnknown,
	}
	for i := range 1 << 6 {
		bit := func(n int) bool { return i&(1<<n) != 0 }
		f := model.Facts{IsGroup: bit(0), Saved: bit(1), Replied: bit(2), CreatedByMe: bit(3), Muted: bit(4), Archived: bit(5)}
		key := Reason(f)
		want, ok := tierOf[key]
		if !ok {
			t.Fatalf("%+v: unknown reason %q", f, key)
		}
		if got := DefaultTier(f); got != want {
			t.Errorf("%+v: Reason %q means %v, DefaultTier says %v", f, key, want, got)
		}
		if (key[:5] == "group") != f.IsGroup {
			t.Errorf("%+v: reason %q for the wrong kind of chat", f, key)
		}
	}
}

func TestWarnings(t *testing.T) {
	foreign := model.Facts{Phone: "447700900123", AdminPhone: "15555550100"}
	tests := []struct {
		name string
		f    model.Facts
		t    model.Tier
		want string
	}{
		{"foreign at real", foreign, model.TierReal, "[Foreign number +44 (yours +1)]"},
		{"foreign at unknown: expected, no warning", foreign, model.TierUnknown, "[]"},
		{"foreign but saved", model.Facts{Phone: "447700900123", AdminPhone: "15555550100", Saved: true}, model.TierKnown, "[]"},
		{"names differ at known", model.Facts{Saved: true, SavedName: "Bob Example", PushName: "Prize Center"}, model.TierKnown, "[WhatsApp name differs from the saved name]"},
		{"first name only", model.Facts{Saved: true, SavedName: "Alice Example", PushName: "alice"}, model.TierKnown, "[]"},
		{"many groups at unknown", model.Facts{CommonGroups: 3}, model.TierUnknown, "[3 groups in common]"},
		{"many groups at real", model.Facts{CommonGroups: 5}, model.TierReal, "[]"},
		{"short link", model.Facts{FirstMessageText: "join bit.ly/example-not-real"}, model.TierUnknown, "[Short link in the first message]"},
		{"plain link", model.Facts{FirstMessageText: "see https://example.com/x"}, model.TierUnknown, "[Link in the first message]"},
		{"link at known", model.Facts{FirstMessageText: "see https://example.com/x"}, model.TierKnown, "[]"},
		{"order", model.Facts{Phone: "447700900123", AdminPhone: "15555550100", FirstMessageText: "bit.ly/x"}, model.TierReal,
			"[Foreign number +44 (yours +1) Short link in the first message]"},
		{"groups never warn", model.Facts{IsGroup: true, CommonGroups: 9}, model.TierSpam, "[]"},
	}
	for _, tt := range tests {
		if got := fmt.Sprint(Warnings(tt.f, tt.t)); got != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
		}
	}
}
