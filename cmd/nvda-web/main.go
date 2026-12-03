// Command nvda-web is a browser-only screen reader for automated accessibility audits.
//
// Copyright (C) 2026 the nvda-web contributors
// Licensed under the GNU GPL, version 3 or later. See LICENSE and NOTICE.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"nvda-web/internal/audit"
	"nvda-web/internal/browser"
	"nvda-web/internal/engine"
	"nvda-web/internal/ia2"
	"nvda-web/internal/mcpserver"
	"nvda-web/internal/report"
)

const version = "0.1.0"

const usage = `nvda-web reads web pages the way the NVDA screen reader does.

  nvda-web read URL               print the page as NVDA reads it
  nvda-web press URL KEY...       press keys and print what NVDA says
  nvda-web audit URL              check the page (text, json or sarif)
  nvda-web keyboard URL           walk the page with the Tab key
  nvda-web tree URL               print the accessibility tree NVDA receives
  nvda-web capabilities           print the compatibility matrix
  nvda-web mcp                    serve coding agents over stdio

Run "nvda-web COMMAND -h" for the flags of a command.

Exit status: 0 success, 1 findings at or above -fail-on, 2 error.
`

// errFindings makes the process exit with status 1.
var errFindings = errors.New("findings")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdout)
	stop()
	switch {
	case errors.Is(err, errFindings):
		os.Exit(1)
	case errors.Is(err, flag.ErrHelp):
	case err != nil:
		fmt.Fprintln(os.Stderr, "nvda-web:", err)
		os.Exit(2)
	}
}

func run(ctx context.Context, args []string, w io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(w, usage)
		return nil
	}
	cmd := args[0]
	fs := flag.NewFlagSet("nvda-web "+cmd, flag.ContinueOnError)
	var o browser.Options
	fs.BoolVar(&o.Headed, "headed", false, "show the browser window")
	fs.StringVar(&o.ExecPath, "browser", "", "path of the Chromium binary; $NVDA_WEB_BROWSER by default")
	fs.StringVar(&o.RemoteURL, "attach", "", "attach to a running browser, such as http://localhost:9222")
	fs.StringVar(&o.UserDataDir, "profile", "", "browser profile directory; a temporary one by default")
	fs.BoolVar(&o.NoSandbox, "no-sandbox", false, "needed when running as root in a container")
	fs.IntVar(&o.Width, "width", 1280, "window width")
	fs.IntVar(&o.Height, "height", 800, "window height")
	format := fs.String("format", "text", "output format: text, json or (audit only) sarif")
	out := fs.String("o", "", "write to this file instead of standard output")
	var ao audit.Options
	failOn := ""
	if cmd == "audit" || cmd == "keyboard" {
		fs.StringVar(&failOn, "fail-on", "", "exit with status 1 for confirmed findings of this severity or worse: critical, serious, moderate or minor")
		fs.IntVar(&ao.MaxTabs, "max-tabs", 200, "stop the keyboard walk after this many key presses")
	}
	if cmd == "audit" {
		fs.BoolVar(&ao.Keyboard, "keyboard", true, "walk the page with the Tab key")
		fs.BoolVar(&ao.Reflow, "reflow", true, "check a 320 pixel wide window")
		fs.BoolVar(&ao.Axe, "axe", false, "also run the embedded axe-core")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if failOn != "" && audit.Severity(failOn).Rank() < 0 {
		return fmt.Errorf("unknown severity %q", failOn)
	}
	if *out != "" {
		f, err := os.Create(*out)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}

	switch cmd {
	case "capabilities":
		if *format == "json" {
			return encode(w, ia2.Capabilities)
		}
		for _, c := range ia2.Capabilities {
			fmt.Fprintf(w, "%-12s  %-38s  %s\n", c.Status, c.Feature, c.Note)
		}
		return nil
	case "mcp":
		m, done := mcpserver.New(ctx, o, version)
		defer done()
		return m.Run(ctx, &mcp.StdioTransport{})
	case "read", "press", "audit", "keyboard", "tree":
	default:
		return fmt.Errorf("unknown command %q; run nvda-web help", cmd)
	}

	if fs.NArg() == 0 {
		return fmt.Errorf("%s needs a URL", cmd)
	}
	s, err := engine.Open(ctx, o)
	if err != nil {
		return err
	}
	defer s.Close()
	if err := s.Navigate(ctx, fs.Arg(0)); err != nil {
		return err
	}
	switch cmd {
	case "read":
		ls, _ := s.Reader.Transcript(0, 1<<30)
		for _, m := range s.Reader.Tree().Source.Incomplete {
			fmt.Fprintln(os.Stderr, "nvda-web: incomplete:", m)
		}
		if *format == "json" {
			return encode(w, ls)
		}
		for _, l := range ls {
			fmt.Fprintln(w, l.Text)
		}
	case "press":
		return press(ctx, s, w, fs.Args()[1:], *format)
	case "tree":
		nodes := mcpserver.Describe(s.Reader.Tree().Root, 1<<30)
		if *format == "json" {
			return encode(w, nodes)
		}
		for _, n := range nodes {
			fmt.Fprintf(w, "%s%s %s %q %s\n", strings.Repeat("  ", n.Depth), n.Ref, n.Role, n.Name, strings.Join(n.States, " "))
		}
	case "audit":
		r, _, err := audit.Run(ctx, s, ao)
		return finish(w, r, *format, failOn, err)
	case "keyboard":
		stops, found, err := audit.Keyboard(ctx, s, ao.MaxTabs)
		src := s.Reader.Tree().Source
		r := &audit.Report{URL: src.URL, Title: src.Title, Findings: []audit.Finding{}, Checks: []string{"keyboard"}}
		r.Add(found...)
		r.Sort()
		if *format == "text" {
			for _, st := range stops {
				fmt.Fprintf(w, "%3d. %s\n", st.Number, strings.Join(st.Speech, " | "))
			}
			fmt.Fprintln(w)
		} else if *format == "json" {
			if err := encode(w, map[string]any{"stops": stops, "report": r}); err != nil {
				return err
			}
			return verdict(r, failOn, err)
		}
		return finish(w, r, *format, failOn, err)
	}
	return nil
}

func press(ctx context.Context, s *engine.Session, w io.Writer, keys []string, format string) error {
	type step struct {
		Key    string   `json:"key"`
		Speech []string `json:"speech"`
	}
	var steps []step
	collect := func(key string) {
		st := step{key, []string{}}
		for _, u := range s.Drain(key) {
			st.Speech = append(st.Speech, u.Text)
		}
		steps = append(steps, st)
		if format != "json" {
			fmt.Fprintf(w, "%s: %s\n", key, strings.Join(st.Speech, " | "))
		}
	}
	collect("(page opens)")
	for _, k := range keys {
		if err := s.Reader.Press(ctx, k); err != nil {
			return fmt.Errorf("key %q: %w", k, err)
		}
		collect(k)
	}
	if format == "json" {
		return encode(w, steps)
	}
	return nil
}

func finish(w io.Writer, r *audit.Report, format, failOn string, err error) error {
	// Write what was found even when a check failed, and still report the failure.
	if werr := report.Write(w, format, r); werr != nil {
		return errors.Join(err, werr)
	}
	return verdict(r, failOn, err)
}

func verdict(r *audit.Report, failOn string, err error) error {
	if err != nil {
		return err
	}
	if failOn != "" && r.Worst(audit.Severity(failOn)) {
		return errFindings
	}
	return nil
}

func encode(w io.Writer, v any) error {
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	e.SetEscapeHTML(false)
	return e.Encode(v)
}
