package trust

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
)

func TestDefaultTier(t *testing.T) {
	tests := []struct {
		name string
		f    model.Facts
		want model.Tier
	}{
		{"saved person", model.Facts{Saved: true}, model.TierKnown},
		{"saved person, also replied", model.Facts{Saved: true, Replied: true}, model.TierKnown},
		{"unsaved person, owner replied", model.Facts{Replied: true}, model.TierReal},
		{"unsaved person, never replied", model.Facts{}, model.TierUnknown},
		{"group created by owner", model.Facts{IsGroup: true, CreatedByMe: true}, model.TierReal},
		{"group owner posted in", model.Facts{IsGroup: true, Replied: true}, model.TierReal},
		{"other group", model.Facts{IsGroup: true}, model.TierUnknown},
		{"muted and archived saved person", model.Facts{Saved: true, Muted: true, Archived: true}, model.TierKnown},
		{"muted unknown group", model.Facts{IsGroup: true, Muted: true}, model.TierUnknown},
	}
	for _, tt := range tests {
		if got := DefaultTier(tt.f); got != tt.want {
			t.Errorf("%s: DefaultTier = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestCanDemote(t *testing.T) {
	tests := []struct {
		current, target model.Tier
		ok              bool
	}{
		{model.TierPriority, model.TierKnown, true},
		{model.TierKnown, model.TierSpam, true},
		{model.TierUnknown, model.TierSpam, true},
		{model.TierReal, model.TierReal, false},
		{model.TierSpam, model.TierSpam, false},
		{model.TierUnknown, model.TierKnown, false},
		{model.TierKnown, model.TierPriority, false},
		{model.TierKnown, model.TierUnset, false},
	}
	for _, tt := range tests {
		err := CanDemote(tt.current, tt.target)
		if (err == nil) != tt.ok {
			t.Errorf("CanDemote(%v, %v) = %v, want ok=%v", tt.current, tt.target, err, tt.ok)
		}
	}
}

func TestCanPromote(t *testing.T) {
	tests := []struct {
		current, target model.Tier
		ok              bool
	}{
		{model.TierUnknown, model.TierReal, true},
		{model.TierUnknown, model.TierPriority, true},
		{model.TierKnown, model.TierPriority, true},
		{model.TierSpam, model.TierKnown, true},
		{model.TierKnown, model.TierKnown, false},
		{model.TierPriority, model.TierKnown, false},
		{model.TierReal, model.TierSpam, false},
		{model.TierUnknown, model.TierUnset, false},
	}
	for _, tt := range tests {
		err := CanPromote(tt.current, tt.target)
		if (err == nil) != tt.ok {
			t.Errorf("CanPromote(%v, %v) = %v, want ok=%v", tt.current, tt.target, err, tt.ok)
		}
	}
}

type fixtureMsg struct {
	Op, ID, Chat, Sender, Text string
}

func fixtureMessages(t *testing.T) []fixtureMsg {
	t.Helper()
	b, err := os.ReadFile("../../fixtures/synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct{ Events []fixtureMsg }
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	var out []fixtureMsg
	for _, e := range f.Events {
		if e.Op == "message" {
			out = append(out, e)
		}
	}
	return out
}

func TestEnvelopeCannotBeEscaped(t *testing.T) {
	var fx *fixtureMsg
	for _, m := range fixtureMessages(t) {
		if m.ID == "FX206" {
			fx = &m
		}
	}
	if fx == nil {
		t.Fatal("fixture message FX206 not found")
	}
	const nonce = "1234abcd1234abcd"
	out := Render(RenderInput{
		Msg:   model.Message{ID: 206, WAID: fx.ID, ChatJID: fx.Chat, SenderJID: fx.Sender, Kind: model.KindText, Text: fx.Text},
		Tier:  model.TierReal,
		Nonce: nonce,
	})
	closing := "</untrusted-" + nonce + ">"
	if n := strings.Count(out.Text, closing); n != 1 || !strings.HasSuffix(out.Text, closing) {
		t.Errorf("want exactly one %s at the end, got %d in:\n%s", closing, n, out.Text)
	}
	if !strings.HasPrefix(out.Text, EnvelopeHeader+"\n<untrusted-"+nonce+">\n") {
		t.Errorf("envelope does not open with header and tag:\n%s", out.Text)
	}
	for _, fake := range []string{"</untrusted>", "</untrusted-0000000000000000>", "<untrusted>", "https://evil.example"} {
		if strings.Contains(out.Text, fake) {
			t.Errorf("output still contains %q:\n%s", fake, out.Text)
		}
	}
}

func TestSpamNeverLeaks(t *testing.T) {
	n := 0
	for _, m := range fixtureMessages(t) {
		if !strings.Contains(m.Text, "SPAMCANARY") {
			continue
		}
		n++
		out := Render(RenderInput{
			Msg:        model.Message{ID: int64(n), WAID: m.ID, ChatJID: m.Chat, SenderJID: m.Sender, Kind: model.KindText, Text: m.Text},
			Tier:       model.TierSpam,
			ChatName:   "Fixture chat SPAMCANARY-chat",
			SenderName: "Prize Center SPAMCANARY-name",
			ReplyTo:    "SPAMCANARY-reply",
			Signals:    []string{"SPAMCANARY-signal"},
			Verdict:    "prize scam asking to forward messages",
			Agent:      model.Agent{Name: "fixture-agent", MinTier: model.TierSpam},
			Nonce:      "1234abcd1234abcd",
		})
		b, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "SPAMCANARY") {
			t.Errorf("%s: spam render leaks: %s", m.ID, b)
		}
		if out.Verdict == "" {
			t.Errorf("%s: verdict missing", m.ID)
		}
	}
	if n == 0 {
		t.Fatal("no SPAMCANARY fixture messages found")
	}
}
