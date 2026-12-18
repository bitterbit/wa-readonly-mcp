// Command wa-readonly-mcp is the single binary: WhatsApp ingest, MCP server, webhooks and admin UI.
//
//	wa-readonly-mcp serve [-data /data] [-replay fixtures/synthetic.json] [-mcp :8080] [-admin 127.0.0.1:8081]
//	wa-readonly-mcp token -name claude-code -min-tier known [-data /data] [-replay] [-webhook URL -webhook-secret S]
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"wa-readonly-mcp/internal/admin"
	"wa-readonly-mcp/internal/events"
	"wa-readonly-mcp/internal/mcp"
	"wa-readonly-mcp/internal/model"
	"wa-readonly-mcp/internal/replay"
	"wa-readonly-mcp/internal/store"
	"wa-readonly-mcp/internal/wa"
)

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(os.Args[2:])
	case "token":
		err = token(os.Args[2:])
	case "version":
		fmt.Println(version)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: wa-readonly-mcp serve|token|version [flags]  (-h for flags)")
	os.Exit(2)
}

// openStore opens app.db, or replay.db for replay mode, so fixtures never mix with real data.
func openStore(dataDir string, replayMode bool) (*store.Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	name := "app.db"
	if replayMode {
		name = "replay.db"
	}
	return store.Open(filepath.Join(dataDir, name))
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	dataDir := fs.String("data", "./data", "data directory (app.db, wa.db)")
	replayPath := fs.String("replay", "", "load this fixture file into a fresh <data>/replay.db instead of connecting to WhatsApp")
	mcpAddr := fs.String("mcp", ":8080", "MCP listen address")
	adminAddr := fs.String("admin", "127.0.0.1:8081", "admin UI listen address (keep it local)")
	pingSpeedup := fs.Int("ping-speedup", 1, "divide every webhook delay by this (smoke tests only)")
	fs.Parse(args)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var (
		st     *store.Store
		waSide model.WA
		runWA  func(context.Context) error
		err    error
	)
	if *replayPath != "" {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			os.Remove(filepath.Join(*dataDir, "replay.db"+suffix))
		}
		if st, err = openStore(*dataDir, true); err != nil {
			return err
		}
		if err := replay.LoadFile(ctx, *replayPath, st, st); err != nil {
			return fmt.Errorf("replay: %w", err)
		}
		owner, _ := st.Owner(ctx)
		waSide = replay.WA{Owner: owner, Version: version}
		slog.Info("replay mode: fixtures loaded", "file", *replayPath, "db", filepath.Join(*dataDir, "replay.db"))
	} else {
		if st, err = openStore(*dataDir, false); err != nil {
			return err
		}
		c, err := wa.New(wa.Config{DBPath: filepath.Join(*dataDir, "wa.db"), Version: version}, st)
		if err != nil {
			return err
		}
		waSide, runWA = c, c.Run
	}
	defer st.Close()

	deps := mcp.Deps{Store: st, WA: waSide, Version: version}
	ev := events.New(deps, nil, nil)
	ev.Timing = events.DefaultTiming.Faster(*pingSpeedup)
	servers := []*http.Server{
		{Addr: *mcpAddr, Handler: mcp.Handler(deps), ReadHeaderTimeout: 10 * time.Second},
		{Addr: *adminAddr, Handler: admin.Handler(admin.Deps{Store: st, WA: waSide, Events: ev, Version: version}), ReadHeaderTimeout: 10 * time.Second},
	}
	errc := make(chan error, 4)
	for _, s := range servers {
		go func() {
			slog.Info("listening", "addr", s.Addr)
			if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- err
			}
		}()
	}
	go func() { errc <- ev.Run(ctx) }()
	if runWA != nil {
		go func() { errc <- runWA(ctx) }()
	}

	select {
	case <-ctx.Done():
	case err = <-errc:
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, s := range servers {
		s.Shutdown(shutdown)
	}
	return err
}

// token creates an agent and prints its token once. Until the admin UI exists, this is how
// agents are added.
func token(args []string) error {
	fs := flag.NewFlagSet("token", flag.ExitOnError)
	dataDir := fs.String("data", "./data", "data directory")
	name := fs.String("name", "", "agent name (unique)")
	minTier := fs.String("min-tier", "known", "lowest tier this agent can see: inner, known, real, unknown or spam")
	replayMode := fs.Bool("replay", false, "add the agent to replay.db (for a server running with -replay)")
	webhook := fs.String("webhook", "", "webhook URL for pings (needs -webhook-secret)")
	webhookSecret := fs.String("webhook-secret", "", "secret that signs webhook deliveries (HMAC-SHA256)")
	fs.Parse(args)
	if *name == "" {
		return errors.New("-name is required")
	}
	if (*webhook == "") != (*webhookSecret == "") {
		return errors.New("-webhook and -webhook-secret go together")
	}
	t, err := model.ParseTier(*minTier)
	if err != nil {
		return err
	}
	st, err := openStore(*dataDir, *replayMode)
	if err != nil {
		return err
	}
	defer st.Close()
	a, tok, err := st.CreateAgent(context.Background(), *name, t)
	if err != nil {
		return err
	}
	if *webhook != "" {
		a.WebhookURL, a.WebhookSecret = *webhook, *webhookSecret
		if err := st.UpdateAgent(context.Background(), a); err != nil {
			return err
		}
	}
	fmt.Fprintf(os.Stderr, "agent %q (id %d, min tier %s) created; the token is shown once:\n", a.Name, a.ID, a.MinTier)
	fmt.Println(tok)
	return nil
}
