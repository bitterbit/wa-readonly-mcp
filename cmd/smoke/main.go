// Command smoke is the MCP client half of scripts/smoke.sh: it calls every tool over
// streamable HTTP against a server running on the synthetic fixtures, and fails if spam
// content leaks or a `known` agent sees chats below its ceiling.
//
//	smoke -url http://127.0.0.1:18080/ -broad <token of an unknown-ceiling agent> -known <token of a known-ceiling agent>
//	smoke -receive 127.0.0.1:18090 -secret <webhook secret>   (webhook receiver, see webhook.go)
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Fixture JIDs (fixtures/synthetic.json).
const (
	carol = "15555550103@s.whatsapp.net"
	vip   = "120363000000000003@g.us" // a stranger's group: the broad agent demotes it to spam
)

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

var (
	verbose  = flag.Bool("v", false, "print every response")
	failures int
)

func fail(format string, args ...any) {
	failures++
	fmt.Fprintf(os.Stderr, "FAIL: "+format+"\n", args...)
}

func connect(url, token string) *sdk.ClientSession {
	c := sdk.NewClient(&sdk.Implementation{Name: "smoke", Version: "0"}, nil)
	cs, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{
		Endpoint: url, HTTPClient: &http.Client{Transport: bearer(token)}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "connect:", err)
		os.Exit(1)
	}
	return cs
}

// call runs one tool, checks the response for spam canaries, and returns its first text content.
func call(cs *sdk.ClientSession, agent, tool string, args map[string]any) string {
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		fail("%s %s: %v", agent, tool, err)
		return ""
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), "SPAMCANARY") {
		fail("%s %s leaked SPAMCANARY: %s", agent, tool, raw)
	}
	text := ""
	if len(res.Content) > 0 {
		if tc, ok := res.Content[0].(*sdk.TextContent); ok {
			text = tc.Text
		}
	}
	status := "ok"
	if res.IsError {
		status = "tool error"
	}
	fmt.Printf("  %-6s %-16s %s (%d bytes)\n", agent, tool, status, len(raw))
	if *verbose {
		fmt.Println("   ", text)
	}
	return text
}

func main() {
	url := flag.String("url", "http://127.0.0.1:18080/", "MCP endpoint")
	broadTok := flag.String("broad", "", "token of an agent with ceiling unknown")
	knownTok := flag.String("known", "", "token of an agent with ceiling known")
	flag.Parse()
	if *receiveAddr != "" {
		receive()
		return
	}

	broad := connect(*url, *broadTok)
	defer broad.Close()
	tools, err := broad.ListTools(context.Background(), nil)
	if err != nil {
		fail("list tools: %v", err)
	} else {
		fmt.Printf("  %d tools listed\n", len(tools.Tools))
	}

	// Every tool once as the broad agent.
	var upd struct {
		Messages []struct {
			ID     int64           `json:"id"`
			Sender string          `json:"sender"`
			Media  json.RawMessage `json:"media"`
		} `json:"messages"`
	}
	json.Unmarshal([]byte(call(broad, "broad", "get_updates", nil)), &upd)
	var mediaID int64
	for _, m := range upd.Messages {
		if m.Media != nil {
			mediaID = m.ID
			break
		}
	}
	if len(upd.Messages) == 0 || mediaID == 0 {
		fail("get_updates returned %d messages and none with media", len(upd.Messages))
	}
	call(broad, "broad", "list_chats", nil)
	call(broad, "broad", "get_messages", map[string]any{"chat": carol})
	call(broad, "broad", "search_messages", map[string]any{"query": "ladder"})
	call(broad, "broad", "search_messages", map[string]any{"query": "SPAMCANARY"})
	call(broad, "broad", "get_media", map[string]any{"message_id": mediaID})
	call(broad, "broad", "get_contact", map[string]any{"jid": carol})
	call(broad, "broad", "search_contacts", map[string]any{"query": "Example"})
	call(broad, "broad", "get_status", nil)
	call(broad, "broad", "annotate", map[string]any{"jid": vip, "note": "stranger's group pushing crypto signals"})
	call(broad, "broad", "demote", map[string]any{"jid": vip, "tier": "spam", "reason": "crypto scam group"})

	// The known agent: same canary check, and its ceiling holds in list_chats.
	known := connect(*url, *knownTok)
	defer known.Close()
	call(known, "known", "get_updates", nil)
	call(known, "known", "search_messages", map[string]any{"query": "SPAMCANARY"})
	var chats struct {
		Chats []struct {
			JID  string `json:"jid"`
			Tier string `json:"tier"`
		} `json:"chats"`
	}
	json.Unmarshal([]byte(call(known, "known", "list_chats", map[string]any{"limit": 200})), &chats)
	if len(chats.Chats) == 0 {
		fail("known agent's list_chats is empty")
	}
	for _, c := range chats.Chats {
		if c.Tier != "priority" && c.Tier != "known" {
			fail("known agent sees %s at tier %q", c.JID, c.Tier)
		}
	}

	if failures > 0 {
		fmt.Fprintf(os.Stderr, "smoke: %d failure(s)\n", failures)
		os.Exit(1)
	}
}
