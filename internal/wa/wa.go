// Package wa is the WhatsApp side: whatsmeow as a linked companion device, used receive-only.
// It pairs, connects, turns events into model.Sink calls, syncs contacts and groups, and
// downloads media on demand.
//
// READ-ONLY RULE: this package must never call SendMessage, SendPresence, SendChatPresence,
// MarkRead, RevokeMessage, SendMediaRetryReceipt, or any group/profile/privacy setter.
// scripts/check-readonly.sh fails the build if it does.
//
// CONTRACT: Config, New, Run, Status and Download are fixed by the lead. Bodies are stubs
// until the ingest agent implements them (wave 1; Download in wave 2).
package wa

import (
	"context"
	"errors"

	"wa-readonly-mcp/internal/model"
)

type Config struct {
	DBPath  string // whatsmeow session store (wa.db), mode 0600
	Version string
}

type Client struct {
	cfg  Config
	sink model.Sink
}

var _ model.WA = (*Client)(nil)

func New(cfg Config, sink model.Sink) (*Client, error) {
	return &Client{cfg: cfg, sink: sink}, nil
}

// Run connects (or waits for pairing via Status().QRCode) and ingests until ctx is done.
// STUB.
func (c *Client) Run(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

// STUB.
func (c *Client) Status() model.Status {
	return model.Status{NeedsQR: true, Mode: "live", Version: c.cfg.Version}
}

// STUB.
func (c *Client) Download(ctx context.Context, ref model.MediaRef) ([]byte, error) {
	return nil, errors.New("wa: download not implemented yet")
}
