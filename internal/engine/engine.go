// Package engine joins the browser and the screen reader into a session. The CLI and
// the MCP server are both thin layers over it.
package engine

import (
	"context"
	"fmt"

	"nvda-web/internal/browser"
	"nvda-web/internal/nvda/browsemode"
	"nvda-web/internal/nvda/config"
)

// Session is one page being used through the screen reader.
type Session struct {
	Page   *browser.Page
	Reader *browsemode.Reader
	Config *config.Config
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
