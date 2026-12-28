// Package model holds the types shared by every package. It is the contract:
// implementers code against it and do not change it; changes go through the lead.
package model

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Tier is a trust level, ordered from least to most trusted.
// A chat or sender with no explicit label gets a default tier from trust.DefaultTier.
type Tier int

const (
	TierUnset    Tier = iota // no label; use the default
	TierSpam                 // metadata and verdict only, never pings
	TierUnknown              // first contact; envelope + signals, media withheld unless allowed
	TierReal                 // real people you don't really know; envelope
	TierKnown                // full text
	TierPriority             // full text, immediate pings; never automatic: the admin sets it, or an agent the admin allowed to promote (was "inner")
)

var tierNames = map[Tier]string{
	TierUnset: "", TierSpam: "spam", TierUnknown: "unknown",
	TierReal: "real", TierKnown: "known", TierPriority: "priority",
}

func (t Tier) String() string { return tierNames[t] }

func ParseTier(s string) (Tier, error) {
	if s == "inner" { // the old name of priority, still accepted from agents and old audit rows
		return TierPriority, nil
	}
	for t, n := range tierNames {
		if n == s && t != TierUnset {
			return t, nil
		}
	}
	return TierUnset, fmt.Errorf("unknown tier %q (want priority, known, real, unknown or spam)", s)
}

func (t Tier) MarshalText() ([]byte, error) { return []byte(t.String()), nil }
func (t *Tier) UnmarshalText(b []byte) error {
	if len(b) == 0 {
		*t = TierUnset
		return nil
	}
	v, err := ParseTier(string(b))
	*t = v
	return err
}

// JIDs are WhatsApp addresses as strings: "15551234567@s.whatsapp.net" (person),
// "120363000000000000@g.us" (group). Ingest normalizes @lid senders to phone JIDs
// when the mapping is known.

type Chat struct {
	JID          string    `json:"jid"`
	Name         string    `json:"name,omitempty"`
	IsGroup      bool      `json:"is_group"`
	CreatedByMe  bool      `json:"created_by_me,omitempty"` // groups only
	Muted        bool      `json:"muted,omitempty"`
	Archived     bool      `json:"archived,omitempty"`
	LastActivity time.Time `json:"last_activity,omitzero"` // set by the store from messages
	ReadUntil    time.Time `json:"read_until,omitzero"`    // the admin has read the chat on their phone up to here; set by ChatRead
}

type Contact struct {
	JID          string `json:"jid"`
	SavedName    string `json:"saved_name,omitempty"`    // from the admin's address book (contact sync)
	PushName     string `json:"push_name,omitempty"`     // what the person calls themselves
	BusinessName string `json:"business_name,omitempty"` // verified business name, if any
}

type Kind string

const (
	KindText     Kind = "text"
	KindImage    Kind = "image"
	KindAudio    Kind = "audio" // includes voice notes
	KindVideo    Kind = "video"
	KindDocument Kind = "document"
	KindSticker  Kind = "sticker"
	KindCall     Kind = "call"  // a WhatsApp call: Text says voice or video and how it went, e.g. "voice call, missed"
	KindOther    Kind = "other" // polls, locations, contacts, reactions...: Text holds a short description
)

// MediaRef is everything needed to download media later. Media bytes are never stored.
type MediaRef struct {
	Mime          string `json:"mime"`
	FileName      string `json:"file_name,omitempty"`
	Size          int64  `json:"size"`
	Seconds       int    `json:"seconds,omitempty"` // audio and video
	Voice         bool   `json:"voice,omitempty"`   // push-to-talk voice note
	DirectPath    string `json:"direct_path"`
	MediaKey      []byte `json:"media_key"`
	FileSHA256    []byte `json:"file_sha256"`
	FileEncSHA256 []byte `json:"file_enc_sha256"`
}

type Message struct {
	ID         int64     `json:"id"`    // store row id: the public message id
	WAID       string    `json:"wa_id"` // WhatsApp's id, unique within the chat
	ChatJID    string    `json:"chat"`
	SenderJID  string    `json:"sender"` // the admin's JID when FromMe
	FromMe     bool      `json:"from_me"`
	Time       time.Time `json:"time"`
	Kind       Kind      `json:"kind"`
	Text       string    `json:"text,omitempty"` // body or caption
	Media      *MediaRef `json:"media,omitempty"`
	ReplyToWA  string    `json:"reply_to_wa,omitempty"` // WAID of the quoted message
	MentionsMe bool      `json:"mentions_me,omitempty"` // @mention of the admin, or a reply to the admin
	EditedAt   time.Time `json:"edited_at,omitzero"`
	DeletedAt  time.Time `json:"deleted_at,omitzero"` // "delete for everyone": Text and Media are blanked
	// History marks a message from WhatsApp's history sync (or an old call): stored and searchable,
	// but no outbox event, so it never pings or shows in get_updates. Not persisted.
	History bool `json:"-"`
}

// Sink is the ingest interface. internal/wa (live) and internal/replay (fixtures) both feed it;
// *store.Store implements it. All methods are idempotent.
type Sink interface {
	UpsertChat(ctx context.Context, c Chat) error
	UpsertContact(ctx context.Context, c Contact) error
	SetGroupMembers(ctx context.Context, groupJID string, members []string) error
	SetAdmin(ctx context.Context, adminJID string) error
	// AddMessage stores a message (ignoring m.ID) and appends an outbox event unless m.History.
	// A duplicate (ChatJID, WAID) is ignored.
	AddMessage(ctx context.Context, m Message) error
	EditMessage(ctx context.Context, chatJID, waID, newText string, at time.Time) error
	DeleteMessage(ctx context.Context, chatJID, waID string, at time.Time) error
	// ChatRead records that the admin read the chat up to at (read) or marked it unread from the
	// message at at on (!read). Reading only moves forward, marking unread only backward.
	ChatRead(ctx context.Context, chatJID string, at time.Time, read bool) error
}

// LabelSource is who set a label.
type LabelSource string

const (
	SourceAdmin LabelSource = "admin" // the admin UI
	SourceAgent LabelSource = "agent" // an agent over MCP
)

// Label is an explicit trust tier set by the admin (admin UI) or an agent (demote).
type Label struct {
	JID       string      `json:"jid"`
	Tier      Tier        `json:"tier"`
	Source    LabelSource `json:"source"`
	SetBy     string      `json:"set_by"` // ActorAdmin or the agent's name
	Reason    string      `json:"reason,omitempty"`
	SetAt     time.Time   `json:"set_at"`
	ExpiresAt time.Time   `json:"expires_at,omitzero"` // zero: never. An expired label counts as none.
}

type Note struct {
	ID   int64     `json:"id"`
	JID  string    `json:"jid"`
	Text string    `json:"text"`
	By   string    `json:"by"`
	At   time.Time `json:"at"`
}

// Facts are what trust needs to compute a default tier and signals for a chat or person.
// The store computes them from stored data; trust interprets them.
type Facts struct {
	JID              string    `json:"jid"`
	IsGroup          bool      `json:"is_group"`
	Saved            bool      `json:"saved"`         // person: in the admin's address book
	Replied          bool      `json:"replied"`       // the admin sent a message in this DM / posted in this group
	CreatedByMe      bool      `json:"created_by_me"` // group: created by the admin
	CommonGroups     int       `json:"common_groups"` // person: groups shared with the admin
	FirstSeen        time.Time `json:"first_seen"`
	Phone            string    `json:"phone,omitempty"`       // person: digits only, with country code; empty for @lid without a mapping
	AdminPhone       string    `json:"admin_phone,omitempty"` // empty until the admin is known
	SavedName        string    `json:"saved_name,omitempty"`
	PushName         string    `json:"push_name,omitempty"`
	FirstMessageText string    `json:"first_message_text,omitempty"` // first message they sent, for link signals
	Muted            bool      `json:"muted,omitempty"`
	Archived         bool      `json:"archived,omitempty"`
}

// Agent is an MCP client with its own token. It sees only chats whose tier is >= MinTier
// (the "tier ceiling" in PLAN.md) and not in ExcludedChats.
type Agent struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	MinTier        Tier      `json:"min_tier"`
	ExcludedChats  []string  `json:"excluded_chats,omitempty"`
	WebhookURL     string    `json:"webhook_url,omitempty"`
	WebhookSecret  string    `json:"-"`
	CanPromote     bool      `json:"can_promote"`      // admin opt-in: may raise tiers (up to priority) via MCP promote, and find chats below MinTier to do so
	CanPromoteTemp bool      `json:"can_promote_temp"` // admin opt-in: may raise a phone number for a limited time via MCP promote_temporarily
	CreatedAt      time.Time `json:"created_at"`
	RevokedAt      time.Time `json:"revoked_at,omitzero"`
}

type EventKind string

const (
	EventMessage EventKind = "message"
	EventEdit    EventKind = "edit"
	EventDelete  EventKind = "delete"
)

// Event is one row of the persistent outbox. Seq is the cursor for get_updates and webhooks.
type Event struct {
	Seq       int64     `json:"seq"`
	Kind      EventKind `json:"kind"`
	ChatJID   string    `json:"chat"`
	MessageID int64     `json:"message_id"`
	At        time.Time `json:"at"`
}

// Audit actors other than agents (an agent's actor is its name).
const (
	ActorAdmin  = "admin"
	ActorEvents = "events"
)

// Audit actions other than MCP tool calls (whose action is the tool name).
const (
	ActionLabel          = "label"
	ActionLabelClear     = "label.clear"
	ActionNote           = "note"
	ActionAgentCreate    = "agent.create"
	ActionAgentUpdate    = "agent.update"
	ActionAgentRevoke    = "agent.revoke"
	ActionWebhookDropped = "webhook.dropped"
)

// AuditEntry records every MCP call and every trust change.
type AuditEntry struct {
	ID     int64           `json:"id"`
	At     time.Time       `json:"at"`
	Actor  string          `json:"actor"`  // agent name or an Actor constant
	Action string          `json:"action"` // tool name or an Action constant
	Target string          `json:"target,omitempty"`
	Detail json.RawMessage `json:"detail,omitempty"`
}

// RenderedMessage is what an agent sees for one message, after trust rules.
// Produced only by trust.Render; MCP responses and webhook bodies carry these.
type RenderedMessage struct {
	ID         int64     `json:"id"`
	Chat       string    `json:"chat"`
	ChatName   string    `json:"chat_name,omitempty"`
	Sender     string    `json:"sender,omitempty"`
	SenderName string    `json:"sender_name,omitempty"`
	FromMe     bool      `json:"from_me,omitempty"`
	Time       time.Time `json:"time"`
	Tier       Tier      `json:"tier"`
	Kind       Kind      `json:"kind"`
	Text       string    `json:"text,omitempty"`  // full, enveloped, or empty (spam / deleted)
	Media      *Media    `json:"media,omitempty"` // nil when withheld
	ReplyTo    string    `json:"reply_to,omitempty"`
	MentionsMe bool      `json:"mentions_me,omitempty"`
	Edited     bool      `json:"edited,omitempty"`
	Deleted    bool      `json:"deleted,omitempty"`
	Unread     bool      `json:"unread,omitempty"`  // not from the admin, and not yet read on the admin's phone
	Signals    []string  `json:"signals,omitempty"` // unknown senders
	Verdict    string    `json:"verdict,omitempty"` // spam: the one-line reason
}

// Media is the agent-facing description of attached media; bytes come from get_media.
type Media struct {
	Mime     string `json:"mime"`
	FileName string `json:"file_name,omitempty"`
	Size     int64  `json:"size"`
	Seconds  int    `json:"seconds,omitempty"`
	Voice    bool   `json:"voice,omitempty"`
}

// Status is the WhatsApp connection state, shown by get_status and the admin UI.
type Status struct {
	Connected     bool      `json:"connected"`
	NeedsQR       bool      `json:"needs_qr"`
	QRCode        string    `json:"-"` // current pairing code, admin UI only
	AdminJID      string    `json:"-"`
	LastMessageAt time.Time `json:"last_message_at,omitzero"`
	Mode          string    `json:"mode"` // "live" or "replay"
	Version       string    `json:"version"`
}

// WA is what the rest of the binary needs from the WhatsApp side.
// internal/wa implements it live; internal/replay implements it offline.
type WA interface {
	Status() Status
	// Download fetches and decrypts media. Never triggers a media-retry request.
	Download(ctx context.Context, ref MediaRef) ([]byte, error)
}
