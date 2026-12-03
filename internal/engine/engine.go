// Package engine joins the browser and the screen reader into a session. The CLI and
// the MCP server are both thin layers over it.
package engine

import (
	"context"
	"fmt"
	"time"

	"nvda-web/internal/browser"
	"nvda-web/internal/nvda/browsemode"
	"nvda-web/internal/nvda/config"
)

// Session is one page being used through the screen reader.
type Session struct {
	Page   *browser.Page
	Reader *browsemode.Reader
	Config *config.Config

	history []Event
}

// Open starts a browser.
func Open(ctx context.Context, o browser.Options) (*Session, error) {
	p, err := browser.Open(ctx, o)
	if err != nil {
		return nil, err
	}
	cfg := config.Default()
	return &Session{Page: p, Config: cfg, Reader: browsemode.New(p, cfg)}, nil
}

// Close ends the session.
func (s *Session) Close() { s.Page.Close() }

// Navigate opens a URL and starts reading it.
func (s *Session) Navigate(ctx context.Context, url string) error {
	if err := s.Page.Navigate(ctx, url); err != nil {
		return err
	}
	if err := s.Reader.Load(ctx); err != nil {
		return fmt.Errorf("read %s: %w", url, err)
	}
	return nil
}

// Event is an announcement with what caused it.
type Event struct {
	browsemode.Utterance
	Trigger string    `json:"trigger"`
	Time    time.Time `json:"time"`
}

// Drain returns the announcements since the last call and adds them to the history.
// JavaScript dialogs count as announcements, because NVDA reads them.
func (s *Session) Drain(trigger string) []browsemode.Utterance {
	out := s.Reader.Take()
	for _, d := range s.Page.TakeDialogs() {
		action := "dismissed"
		if d.Accepted {
			action = "accepted"
		}
		out = append(out, browsemode.Utterance{Kind: "dialog", Text: fmt.Sprintf("%s: %s (%s automatically)", d.Type, d.Message, action)})
	}
	for _, u := range out {
		s.history = append(s.history, Event{u, trigger, time.Now()})
	}
	if n := len(s.history); n > 5000 {
		s.history = s.history[n-5000:]
	}
	return out
}

// History returns the last announcements of the session.
func (s *Session) History(last int) []Event {
	return s.history[max(0, len(s.history)-last):]
}
