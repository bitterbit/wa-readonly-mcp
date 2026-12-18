package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// The webhook half of smoke: with -receive, smoke is a webhook receiver instead of an MCP client.
// It verifies every delivery's signature, fails on SPAMCANARY, and exits 0 once an immediate
// ping for the priority fixture chat arrives.
var (
	receiveAddr = flag.String("receive", "", "run as a webhook receiver on this address")
	secret      = flag.String("secret", "", "webhook secret (with -receive)")
	timeout     = flag.Duration("timeout", time.Minute, "how long to wait for the ping (with -receive)")
)

const friends = "120363000000000001@g.us" // the priority fixture chat

// verify is the receiver-side check from the internal/events package doc, written out independently.
func verify(timestamp, signature string, body []byte) bool {
	mac := hmac.New(sha256.New, []byte(*secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	return hmac.Equal([]byte("sha256="+hex.EncodeToString(mac.Sum(nil))), []byte(signature))
}

func receive() {
	done := make(chan error, 1)
	report := func(err error) {
		select {
		case done <- err:
		default:
		}
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var d struct {
			Type     string `json:"type"`
			Messages []struct {
				Chat string `json:"chat"`
			} `json:"messages"`
		}
		switch {
		case !verify(r.Header.Get("X-Timestamp"), r.Header.Get("X-Signature"), body):
			report(fmt.Errorf("bad signature on %s", body))
		case strings.Contains(string(body), "SPAMCANARY"):
			report(fmt.Errorf("delivery leaked SPAMCANARY: %s", body))
		case json.Unmarshal(body, &d) != nil:
			report(fmt.Errorf("bad JSON: %s", body))
		default:
			fmt.Printf("  webhook %-9s %d messages, signature ok\n", d.Type, len(d.Messages))
			if *verbose {
				fmt.Println("   ", string(body))
			}
			for _, m := range d.Messages {
				if d.Type == "immediate" && m.Chat == friends {
					report(nil)
				}
			}
		}
	})
	srv := &http.Server{Addr: *receiveAddr, Handler: h, ReadHeaderTimeout: 5 * time.Second}
	go func() { report(srv.ListenAndServe()) }()
	var err error
	select {
	case err = <-done:
	case <-time.After(*timeout):
		err = fmt.Errorf("no immediate ping for the priority chat within %v", *timeout)
	}
	srv.Close()
	if err != nil {
		fmt.Fprintln(os.Stderr, "FAIL: webhook:", err)
		os.Exit(1)
	}
}
