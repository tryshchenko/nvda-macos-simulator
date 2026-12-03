package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"nvda-web/internal/browser"
	"nvda-web/internal/browser/browsertest"
)

type client struct {
	t   *testing.T
	ctx context.Context
	s   *mcp.ClientSession
}

func connect(t *testing.T) *client {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	m, done := New(context.Background(), browser.Options{}, "test")
	a, b := mcp.NewInMemoryTransports()
	go m.Run(ctx, a)
	s, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(); done(); cancel() })
	return &client{t, ctx, s}
}

// call runs a tool and returns its JSON result and whether it was an error.
func (c *client) call(tool string, args map[string]any) (string, bool) {
	c.t.Helper()
	r, err := c.s.CallTool(c.ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		c.t.Fatalf("%s: %v", tool, err)
	}
	if len(r.Content) == 0 {
		return "", r.IsError
	}
	if t, ok := r.Content[0].(*mcp.TextContent); ok {
		return t.Text, r.IsError
	}
	return "image", r.IsError
}

func (c *client) expect(tool string, args map[string]any, want ...string) string {
	c.t.Helper()
	got, isErr := c.call(tool, args)
	if isErr {
		c.t.Fatalf("%s failed: %s", tool, got)
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			c.t.Errorf("%s %v: missing %q in\n%s", tool, args, w, got)
		}
	}
	return got
}

// TestJourney is the acceptance test: an agent completes and audits a whole journey
// through the protocol alone.
func TestJourney(t *testing.T) {
	c := connect(t)
	if got, isErr := c.call("read", nil); !isErr || !strings.Contains(got, "navigate") {
		t.Fatalf("read before navigate = %q, want a helpful error", got)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir("../audit/testdata")))
	defer srv.Close()
	got, isErr := c.call("navigate", map[string]any{"url": srv.URL + "/good.html"})
	if isErr && strings.Contains(got, "start browser") {
		browsertest.Unavailable(t, errors.New(got))
	}
	c.expect("read", nil, "heading  level 1  Order tea", "A cup of tea")
	c.expect("jump", map[string]any{"type": "heading"}, "Order tea  heading  level 1")
	c.expect("press", map[string]any{"keys": []string{"e"}}, "Name  edit")
	c.expect("press", map[string]any{"keys": []string{"enter"}}, "Focus mode")

	// Submit the empty form, hear the error, fix it.
	c.expect("press", map[string]any{"keys": []string{"enter"}}, "Enter your name", "invalid entry")
	c.expect("type_text", map[string]any{"text": "Ada"})
	c.expect("press", map[string]any{"keys": []string{"enter", "escape"}}, "Browse mode")

	var list elementsOut
	if err := json.Unmarshal([]byte(c.expect("elements", map[string]any{"type": "button"}, "Delivery details")), &list); err != nil {
		t.Fatal(err)
	}
	ref := ""
	for _, e := range list.Elements {
		if strings.HasPrefix(e.Label, "Delivery details") {
			ref = e.Ref
		}
	}
	c.expect("inspect", map[string]any{"ref": ref}, "ROLE_SYSTEM_PUSHBUTTON", "aria-haspopup")
	c.expect("screenshot", map[string]any{"ref": ref}, "image")
	c.expect("test_dialog", map[string]any{"ref": ref}, "Delivery  dialog", `"findings":[]`)
	c.expect("audit", map[string]any{"keyboard": true}, `"checks":["static","keyboard"]`)
	c.expect("history", nil, "Enter your name")

	c.expect("navigate", map[string]any{"url": srv.URL + "/bad-trap.html"})
	if got, isErr := c.call("inspect", map[string]any{"ref": ref}); !isErr || !strings.Contains(got, "stale") {
		t.Errorf("stale reference gave %q, want an error", got)
	}
	c.expect("keyboard_audit", nil, "keyboard-trap", "2.1.2 No Keyboard Trap (A)", "confirmed", `"steps"`)
}
