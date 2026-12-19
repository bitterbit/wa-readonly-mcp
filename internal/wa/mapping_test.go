package wa

import (
	"reflect"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
)

// Fictional values only (+1 202-555-01xx).
var (
	admin    = types.NewJID("12025550100", types.DefaultUserServer)
	adminLID = types.NewJID("900000000000100", types.HiddenUserServer)
	alice    = types.NewJID("12025550101", types.DefaultUserServer)
	group    = types.NewJID("120363000000000001", types.GroupServer)
	at       = time.Date(2026, 3, 1, 9, 30, 0, 0, time.UTC)
)

func event(chat, sender types.JID, id string, raw *waE2E.Message) *events.Message {
	e := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: chat.Server == types.GroupServer},
			ID:            id,
			Timestamp:     at,
		},
		RawMessage: raw,
	}
	return e.UnwrapRaw()
}

func TestToModel(t *testing.T) {
	base := func(chat types.JID, id string) model.Message {
		return model.Message{WAID: id, ChatJID: chat.String(), SenderJID: alice.String(), Time: at}
	}
	tests := []struct {
		name string
		evt  *events.Message
		op   op
		want func(m model.Message) model.Message
	}{
		{
			name: "text",
			evt:  event(alice, alice, "M1", &waE2E.Message{Conversation: ptr("see you at noon")}),
			op:   opAdd,
			want: func(m model.Message) model.Message { m.Kind, m.Text = model.KindText, "see you at noon"; return m },
		},
		{
			name: "image with caption",
			evt: event(alice, alice, "M2", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
				Caption: ptr("the view"), Mimetype: ptr("image/jpeg"), FileLength: ptr[uint64](2048),
				DirectPath: ptr("/v/t62/fake-image"), MediaKey: []byte{1}, FileSHA256: []byte{2}, FileEncSHA256: []byte{3},
			}}),
			op: opAdd,
			want: func(m model.Message) model.Message {
				m.Kind, m.Text = model.KindImage, "the view"
				m.Media = &model.MediaRef{Mime: "image/jpeg", Size: 2048, DirectPath: "/v/t62/fake-image",
					MediaKey: []byte{1}, FileSHA256: []byte{2}, FileEncSHA256: []byte{3}}
				return m
			},
		},
		{
			name: "voice note",
			evt: event(alice, alice, "M3", &waE2E.Message{AudioMessage: &waE2E.AudioMessage{
				Mimetype: ptr("audio/ogg; codecs=opus"), FileLength: ptr[uint64](9000), Seconds: ptr[uint32](7), PTT: ptr(true),
				DirectPath: ptr("/v/t62/fake-voice"), MediaKey: []byte{4}, FileSHA256: []byte{5}, FileEncSHA256: []byte{6},
			}}),
			op: opAdd,
			want: func(m model.Message) model.Message {
				m.Kind = model.KindAudio
				m.Media = &model.MediaRef{Mime: "audio/ogg; codecs=opus", Size: 9000, Seconds: 7, Voice: true,
					DirectPath: "/v/t62/fake-voice", MediaKey: []byte{4}, FileSHA256: []byte{5}, FileEncSHA256: []byte{6}}
				return m
			},
		},
		{
			name: "reply to the admin with an @lid mention of the admin",
			evt: event(group, alice, "M4", &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text: ptr("@you agreed"),
				ContextInfo: &waE2E.ContextInfo{StanzaID: ptr("M0"), Participant: ptr(admin.String()),
					MentionedJID: []string{adminLID.String()}},
			}}),
			op: opAdd,
			want: func(m model.Message) model.Message {
				m.Kind, m.Text, m.ReplyToWA, m.MentionsMe = model.KindText, "@you agreed", "M0", true
				return m
			},
		},
		{
			name: "edit",
			evt: event(alice, alice, "M6", &waE2E.Message{EditedMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{
				ProtocolMessage: &waE2E.ProtocolMessage{
					Key:           &waCommon.MessageKey{ID: ptr("M1")},
					Type:          waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
					EditedMessage: &waE2E.Message{Conversation: ptr("see you at one")},
				},
			}}}),
			op:   opEdit,
			want: func(m model.Message) model.Message { m.WAID, m.Text = "M1", "see you at one"; return m },
		},
		{
			name: "revoke",
			evt: event(alice, alice, "M7", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
				Key: &waCommon.MessageKey{ID: ptr("M1")}, Type: waE2E.ProtocolMessage_REVOKE.Enum(),
			}}),
			op:   opDelete,
			want: func(m model.Message) model.Message { m.WAID = "M1"; return m },
		},
		{
			name: "reaction is ignored",
			evt: event(alice, alice, "M8", &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
				Key: &waCommon.MessageKey{ID: ptr("M1")}, Text: ptr("+1"),
			}}),
			op: opSkip,
		},
		{
			name: "status broadcast is ignored",
			evt:  event(types.StatusBroadcastJID, alice, "M9", &waE2E.Message{Conversation: ptr("my story")}),
			op:   opSkip,
		},
	}
	isMe := adminMatcher(admin, adminLID)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotOp, got := toModel(tt.evt, isMe)
			if gotOp != tt.op {
				t.Fatalf("op = %v, want %v", gotOp, tt.op)
			}
			if tt.want == nil {
				return
			}
			want := tt.want(base(tt.evt.Info.Chat, tt.evt.Info.ID))
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got  %+v\nwant %+v", got, want)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }
