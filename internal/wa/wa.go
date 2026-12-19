// Package wa is the WhatsApp side: whatsmeow as a linked companion device, used receive-only.
// It pairs, connects, turns events into model.Sink calls, syncs contacts and groups, and
// downloads media on demand.
//
// READ-ONLY RULE: this package must never call SendMessage, SendPresence, SendChatPresence,
// MarkRead, RevokeMessage, SendMediaRetryReceipt, or any group/profile/privacy setter.
// scripts/check-readonly.sh fails the build if it does.
//
// CONTRACT: Config, New, Run, Status and Download are fixed by the lead.
package wa

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/skip2/go-qrcode"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	waLog "go.mau.fi/whatsmeow/util/log"
	_ "modernc.org/sqlite"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
)

type Config struct {
	DBPath  string // whatsmeow session store (wa.db), mode 0600
	Version string
}

type Client struct {
	cfg  Config
	sink model.Sink

	mu     sync.Mutex
	status model.Status
	cli    *whatsmeow.Client // current client; nil before Run

	chatMu   sync.Mutex // serializes read-modify-write of chat rows
	muteSync sync.Once
	nameSync sync.Once
}

var _ model.WA = (*Client)(nil)

func New(cfg Config, sink model.Sink) (*Client, error) {
	return &Client{cfg: cfg, sink: sink, status: model.Status{Mode: "live", Version: cfg.Version}}, nil
}

// Run connects (or waits for pairing via Status().QRCode) and ingests until ctx is done.
func (c *Client) Run(ctx context.Context) error {
	store.SetOSInfo("wa-readonly-mcp", [3]uint32{0, 1, 0})
	container, err := sqlstore.New(ctx, "sqlite", "file:"+c.cfg.DBPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)", waLog.Noop)
	if err != nil {
		return err
	}
	defer container.Close()
	if err := os.Chmod(c.cfg.DBPath, 0o600); err != nil {
		return err
	}

	for ctx.Err() == nil {
		device, err := container.GetFirstDevice(ctx)
		if err != nil {
			return err
		}
		cli := whatsmeow.NewClient(device, waLog.Stdout("whatsmeow", "WARN", false))
		// Without this, full app-state syncs (the first link, and the mute resync below) update
		// whatsmeow's own store but emit no Mute/Archive/Contact events, so we'd never see them.
		cli.EmitAppStateEventsOnFullSync = true
		loggedOut := make(chan struct{}, 1)
		cli.AddEventHandler(c.handler(ctx, cli, loggedOut))
		c.mu.Lock()
		c.cli = cli
		c.mu.Unlock()

		if cli.Store.ID == nil {
			c.update(func(s *model.Status) { s.NeedsQR, s.Connected = true, false })
			if !c.pair(ctx, cli) {
				cli.Disconnect()
				cli.RemoveEventHandlers()
				pause(ctx, 5*time.Second)
				continue
			}
		} else if err := cli.Connect(); err != nil {
			slog.Warn("wa: connect failed, retrying", "err", err)
			cli.Disconnect()
			cli.RemoveEventHandlers()
			pause(ctx, 10*time.Second)
			continue
		}

		select {
		case <-ctx.Done():
		case <-loggedOut:
			slog.Warn("wa: logged out by the phone; pairing again")
		}
		cli.Disconnect()
		cli.RemoveEventHandlers()
		pause(ctx, 2*time.Second)
	}
	c.update(func(s *model.Status) { s.Connected = false })
	return nil
}

// pair shows QR codes until the phone scans one. It returns false when the codes run out,
// pairing fails or ctx is done.
func (c *Client) pair(ctx context.Context, cli *whatsmeow.Client) bool {
	qrChan, err := cli.GetQRChannel(ctx)
	if err != nil {
		slog.Warn("wa: QR channel", "err", err)
		return false
	}
	if err := cli.Connect(); err != nil {
		slog.Warn("wa: connect for pairing failed", "err", err)
		return false
	}
	qrPath := filepath.Join(filepath.Dir(c.cfg.DBPath), "qr.png")
	defer os.Remove(qrPath)
	for item := range qrChan {
		switch item.Event {
		case whatsmeow.QRChannelEventCode:
			c.update(func(s *model.Status) { s.QRCode = item.Code })
			if err := writeQR(qrPath, item.Code); err != nil {
				slog.Warn("wa: writing QR image", "err", err)
			} else {
				slog.Info("wa: not paired; scan the QR code in WhatsApp > Linked devices", "path", qrPath, "valid", item.Timeout)
			}
		case whatsmeow.QRChannelSuccess.Event:
			c.update(func(s *model.Status) { s.QRCode, s.NeedsQR = "", false })
			slog.Info("wa: paired")
			return true
		default:
			slog.Warn("wa: pairing ended", "event", item.Event, "err", item.Error)
		}
	}
	c.update(func(s *model.Status) { s.QRCode = "" })
	return false
}

func writeQR(path, code string) error {
	png, err := qrcode.Encode(code, qrcode.Medium, 512)
	if err != nil {
		return err
	}
	os.Remove(path) // so a stale file with other permissions doesn't survive
	return os.WriteFile(path, png, 0o600)
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (c *Client) update(f func(*model.Status)) {
	c.mu.Lock()
	f(&c.status)
	c.mu.Unlock()
}

// Status is safe for concurrent use.
func (c *Client) Status() model.Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

// Download fetches and decrypts media. It never sends a media retry request: expired media
// returns the error.
func (c *Client) Download(ctx context.Context, ref model.MediaRef) ([]byte, error) {
	c.mu.Lock()
	cli := c.cli
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return nil, errors.New("wa: not connected")
	}
	return cli.DownloadMediaWithPath(ctx, ref.DirectPath, ref.FileEncSHA256, ref.FileSHA256, ref.MediaKey, mediaType(ref), "", false)
}

// mediaType picks the decryption key type. Only documents have a file name, so a file name
// means document whatever the MIME type (a PNG sent as a file uses document keys).
func mediaType(ref model.MediaRef) whatsmeow.MediaType {
	switch {
	case ref.FileName != "":
		return whatsmeow.MediaDocument
	case strings.HasPrefix(ref.Mime, "image/"):
		return whatsmeow.MediaImage
	case strings.HasPrefix(ref.Mime, "video/"):
		return whatsmeow.MediaVideo
	case strings.HasPrefix(ref.Mime, "audio/"):
		return whatsmeow.MediaAudio
	default:
		return whatsmeow.MediaDocument
	}
}

// pn maps an @lid JID to its phone JID using alt or the LID store; anything else loses its
// device part. With no mapping the LID is kept.
func pn(ctx context.Context, cli *whatsmeow.Client, jid, alt types.JID) types.JID {
	if jid.Server != types.HiddenUserServer {
		return jid.ToNonAD()
	}
	if alt.Server == types.DefaultUserServer {
		return alt.ToNonAD()
	}
	if p, err := cli.Store.LIDs.GetPNForLID(ctx, jid.ToNonAD()); err == nil && !p.IsEmpty() {
		return p.ToNonAD()
	}
	return jid.ToNonAD()
}
