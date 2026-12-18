// Command spike is the phase 0 experiment: link as a companion device, receive only, and
// log the *shapes* of what arrives (types, counts, ages, which fields are set), never message
// text, names or numbers. It answers PLAN.md's phase 0 questions. Throwaway; not shipped.
//
//	go run ./cmd/spike -dir ./data-spike
//
// The QR code is written to <dir>/qr.png (and opened on macOS). Shapes go to stdout as JSON lines.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/skip2/go-qrcode"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	_ "modernc.org/sqlite"
)

var (
	codeRe = regexp.MustCompile(`\b\d{4,8}\b|\b\d{3}[- ]\d{3}\b`)
	linkRe = regexp.MustCompile(`(?i)https?://|www\.`)
	outMu  sync.Mutex
)

func emit(kind string, fields map[string]any) {
	fields["t"] = time.Now().UTC().Format(time.RFC3339)
	fields["kind"] = kind
	b, _ := json.Marshal(fields)
	outMu.Lock()
	fmt.Println(string(b))
	outMu.Unlock()
}

func server(j types.JID) string { return j.Server } // "s.whatsapp.net", "g.us", "lid", "broadcast", "newsletter"

// msgType names the populated content field without reading its content.
func msgType(m *waE2E.Message) string {
	switch {
	case m == nil:
		return "nil"
	case m.GetConversation() != "" || m.GetExtendedTextMessage() != nil:
		return "text"
	case m.GetImageMessage() != nil:
		return "image"
	case m.GetAudioMessage() != nil:
		if m.GetAudioMessage().GetPTT() {
			return "voice"
		}
		return "audio"
	case m.GetVideoMessage() != nil:
		return "video"
	case m.GetDocumentMessage() != nil:
		return "document"
	case m.GetStickerMessage() != nil:
		return "sticker"
	case m.GetReactionMessage() != nil:
		return "reaction"
	case m.GetProtocolMessage() != nil:
		return "protocol:" + m.GetProtocolMessage().GetType().String()
	case m.GetPollCreationMessage() != nil || m.GetPollCreationMessageV3() != nil:
		return "poll"
	case m.GetLocationMessage() != nil:
		return "location"
	case m.GetContactMessage() != nil:
		return "contact"
	default:
		return "other"
	}
}

func textOf(m *waE2E.Message) string {
	if t := m.GetConversation(); t != "" {
		return t
	}
	if t := m.GetExtendedTextMessage().GetText(); t != "" {
		return t
	}
	return m.GetImageMessage().GetCaption()
}

func main() {
	dir := flag.String("dir", "./data-spike", "where the spike's session (wa.db) and qr.png live; never commit it")
	tryDownload := flag.Bool("download", true, "try downloading the first image and voice note seen (bytes are discarded)")
	flag.Parse()
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		panic(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store.SetOSInfo("wa-readonly-mcp spike", [3]uint32{0, 1, 0})
	dbPath := filepath.Join(*dir, "wa.db")
	container, err := sqlstore.New(ctx, "sqlite", "file:"+dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)", waLog.Noop)
	if err != nil {
		panic(err)
	}
	os.Chmod(dbPath, 0o600)
	device, err := container.GetFirstDevice(ctx)
	if err != nil {
		panic(err)
	}
	cli := whatsmeow.NewClient(device, waLog.Stdout("wa", "WARN", false))

	var (
		mu                  sync.Mutex
		counts              = map[string]int{}
		histConvs, histMsgs int
		oldest              time.Time
		downloadedImage     bool
		downloadedVoice     bool
	)
	tryDL := func(kind string, msg *waE2E.Message) {
		start := time.Now()
		data, err := cli.DownloadAny(ctx, msg)
		f := map[string]any{"media": kind, "ok": err == nil, "bytes": len(data), "ms": time.Since(start).Milliseconds()}
		if err != nil {
			f["error"] = err.Error()
		}
		emit("download", f)
	}

	cli.AddEventHandler(func(evt any) {
		mu.Lock()
		counts[fmt.Sprintf("%T", evt)]++
		mu.Unlock()
		switch e := evt.(type) {
		case *events.Message:
			mt := msgType(e.Message)
			text := textOf(e.Message)
			f := map[string]any{
				"chat_server": server(e.Info.Chat), "sender_server": server(e.Info.Sender),
				"is_group": e.Info.IsGroup, "from_me": e.Info.IsFromMe, "type": mt,
				"age_s": int(time.Since(e.Info.Timestamp).Seconds()), "edit": e.IsEdit,
				"has_push_name": e.Info.PushName != "", "verified_business": e.Info.VerifiedName != nil,
				"text_len": len(text), "looks_like_code": codeRe.MatchString(text), "has_link": linkRe.MatchString(text),
				"has_sender_alt": !e.Info.SenderAlt.IsEmpty(),
			}
			if e.Info.Sender.Server == types.HiddenUserServer {
				pn, err := cli.Store.LIDs.GetPNForLID(ctx, e.Info.Sender)
				f["lid_maps_to_pn"] = err == nil && !pn.IsEmpty()
			}
			emit("message", f)
			if *tryDownload && !e.Info.IsFromMe {
				if mt == "image" && !downloadedImage {
					downloadedImage = true
					go tryDL("image", e.Message)
				}
				if mt == "voice" && !downloadedVoice {
					downloadedVoice = true
					go tryDL("voice", e.Message)
				}
			}
		case *events.HistorySync:
			convs := e.Data.GetConversations()
			n := 0
			for _, c := range convs {
				for _, m := range c.GetMessages() {
					n++
					ts := time.Unix(int64(m.GetMessage().GetMessageTimestamp()), 0)
					mu.Lock()
					if oldest.IsZero() || ts.Before(oldest) {
						oldest = ts
					}
					mu.Unlock()
				}
			}
			mu.Lock()
			histConvs += len(convs)
			histMsgs += n
			o := oldest
			mu.Unlock()
			emit("history_sync", map[string]any{"sync_type": e.Data.GetSyncType().String(), "chunk": e.Data.GetChunkOrder(),
				"progress": e.Data.GetProgress(), "conversations": len(convs), "messages": n,
				"pushnames": len(e.Data.GetPushnames()), "oldest_days": int(time.Since(o).Hours() / 24)})
		case *events.AppStateSyncComplete:
			emit("app_state_complete", map[string]any{"name": string(e.Name)})
			reportContacts(ctx, cli)
		case *events.Connected:
			emit("connected", map[string]any{})
			reportContacts(ctx, cli)
		case *events.LoggedOut:
			emit("logged_out", map[string]any{"reason": e.Reason.String()})
		case *events.Receipt, *events.Presence, *events.ChatPresence:
			// counted only
		}
	})

	if cli.Store.ID == nil {
		qrChan, _ := cli.GetQRChannel(ctx)
		if err := cli.Connect(); err != nil {
			panic(err)
		}
		qrPath := filepath.Join(*dir, "qr.png")
		for item := range qrChan {
			switch item.Event {
			case "code":
				if err := qrcode.WriteFile(item.Code, qrcode.Medium, 512, qrPath); err != nil {
					panic(err)
				}
				emit("qr", map[string]any{"path": qrPath, "valid_s": int(item.Timeout.Seconds())})
				if runtime.GOOS == "darwin" {
					exec.Command("open", qrPath).Run()
				}
			default:
				emit("pair", map[string]any{"event": item.Event})
			}
		}
		os.Remove(qrPath)
	} else if err := cli.Connect(); err != nil {
		panic(err)
	}

	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			mu.Lock()
			emit("summary", map[string]any{"event_counts": counts, "history_conversations": histConvs,
				"history_messages": histMsgs, "oldest_days": int(time.Since(oldest).Hours() / 24)})
			mu.Unlock()
			cli.Disconnect()
			return
		case <-ticker.C:
			mu.Lock()
			emit("tick", map[string]any{"event_counts": counts, "history_messages": histMsgs})
			mu.Unlock()
		}
	}
}

// reportContacts counts which name fields contact sync filled in. Counts only, no names.
func reportContacts(ctx context.Context, cli *whatsmeow.Client) {
	all, err := cli.Store.Contacts.GetAllContacts(ctx)
	if err != nil {
		emit("contacts", map[string]any{"error": err.Error()})
		return
	}
	var full, first, push, biz, lid int
	for jid, c := range all {
		if c.FullName != "" {
			full++
		}
		if c.FirstName != "" {
			first++
		}
		if c.PushName != "" {
			push++
		}
		if c.BusinessName != "" {
			biz++
		}
		if jid.Server == types.HiddenUserServer {
			lid++
		}
	}
	emit("contacts", map[string]any{"total": len(all), "with_full_name": full, "with_first_name": first,
		"with_push_name": push, "with_business_name": biz, "lid_entries": lid})
}
