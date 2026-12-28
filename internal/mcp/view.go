package mcp

import (
	"context"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
	"github.com/bitterbit/wa-readonly-mcp/internal/trust"
)

// view is one agent's view for one tool call (or one Updates call): it resolves tiers,
// decides visibility and renders with a single nonce.
type view struct {
	d     Deps
	r     trust.Resolver
	a     model.Agent
	nonce string
	tiers map[string]model.Tier // chat and person tiers, cached for this call
}

func newView(d Deps, a model.Agent) *view {
	return &view{d: d, r: trust.Resolver{L: d.Store}, a: a, nonce: trust.NewNonce(), tiers: map[string]model.Tier{}}
}

func (v *view) tier(ctx context.Context, jid string) (model.Tier, error) {
	if t, ok := v.tiers[jid]; ok {
		return t, nil
	}
	t, err := v.r.Tier(ctx, jid)
	if err == nil {
		v.tiers[jid] = t
	}
	return t, err
}

// visible reports whether the agent may see a chat (or a person, by their own tier).
func (v *view) visible(ctx context.Context, jid string) (bool, model.Tier, error) {
	t, err := v.tier(ctx, jid)
	if err != nil {
		return false, t, err
	}
	return trust.Visible(v.a, jid, t), t, nil
}

// chatExists is true for a stored chat the agent may see. Missing and invisible look the same.
func (v *view) chatExists(ctx context.Context, jid string) (bool, error) {
	if _, ok, err := v.d.Store.Chat(ctx, jid); err != nil || !ok {
		return false, err
	}
	ok, _, err := v.visible(ctx, jid)
	return ok, err
}

// messageTier is the tier a message shows at, and whether the agent may see it at all:
// its chat must be visible, and so must the message's own tier (a spam sender inside a
// visible group stays hidden from agents above spam).
func (v *view) messageTier(ctx context.Context, m model.Message) (model.Tier, bool, error) {
	ok, _, err := v.visible(ctx, m.ChatJID)
	if err != nil || !ok {
		return model.TierUnset, false, err
	}
	t, err := v.r.MessageTier(ctx, m.ChatJID, m.SenderJID)
	if err != nil {
		return t, false, err
	}
	return t, trust.Visible(v.a, m.ChatJID, t), nil
}

// render returns what the agent sees of m; ok is false if it may not see it.
func (v *view) render(ctx context.Context, m model.Message) (model.RenderedMessage, bool, error) {
	t, ok, err := v.messageTier(ctx, m)
	if err != nil || !ok {
		return model.RenderedMessage{}, false, err
	}
	st := v.d.Store
	in := trust.RenderInput{Msg: m, Tier: t, Agent: v.a, Nonce: v.nonce}
	c, _, err := st.Chat(ctx, m.ChatJID)
	if err != nil {
		return model.RenderedMessage{}, false, err
	}
	in.ReadUntil = c.ReadUntil
	if in.ChatName, err = st.DisplayName(ctx, m.ChatJID); err != nil {
		return model.RenderedMessage{}, false, err
	}
	if !m.FromMe {
		if in.SenderName, err = st.DisplayName(ctx, m.SenderJID); err != nil {
			return model.RenderedMessage{}, false, err
		}
	}
	if m.ReplyToWA != "" {
		q, ok, err := st.MessageByWA(ctx, m.ChatJID, m.ReplyToWA)
		if err != nil {
			return model.RenderedMessage{}, false, err
		}
		if ok {
			// A quote of a hidden (spam) message must not carry its text along.
			qt, qok, err := v.messageTier(ctx, q)
			if err != nil {
				return model.RenderedMessage{}, false, err
			}
			if qok && qt != model.TierSpam {
				in.ReplyTo = preview(q.Text, 80)
			}
		}
	}
	switch t {
	case model.TierUnknown:
		f, err := st.Facts(ctx, m.SenderJID)
		if err != nil {
			return model.RenderedMessage{}, false, err
		}
		in.Signals = trust.Signals(f)
	case model.TierSpam:
		if in.Verdict, err = v.verdict(ctx, m.SenderJID, m.ChatJID); err != nil {
			return model.RenderedMessage{}, false, err
		}
	}
	return trust.Render(in), true, nil
}

// verdict is the admin's reason on the first spam label among jids. An agent's reason is never
// shown to agents: it would be a hidden channel between them.
func (v *view) verdict(ctx context.Context, jids ...string) (string, error) {
	for _, jid := range jids {
		l, err := v.d.Store.Label(ctx, jid)
		if err != nil {
			return "", err
		}
		if l != nil && l.Tier == model.TierSpam && l.Source == model.SourceAdmin {
			return l.Reason, nil
		}
	}
	return "", nil
}

// name renders a raw chat or contact name through trust's rules for its tier
// (enveloped tiers get a cleaned single line; spam gets none).
func (v *view) name(jid string, t model.Tier, raw string) string {
	return trust.Render(trust.RenderInput{
		Msg: model.Message{ChatJID: jid, SenderJID: jid, Kind: model.KindText}, Tier: t,
		ChatName: raw, Agent: v.a, Nonce: v.nonce,
	}).ChatName
}

func preview(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
