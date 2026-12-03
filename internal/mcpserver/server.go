// Package mcpserver exposes a screen reader session to coding agents over MCP.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"nvda-web/internal/audit"
	"nvda-web/internal/ax"
	"nvda-web/internal/browser"
	"nvda-web/internal/engine"
	"nvda-web/internal/ia2"
	"nvda-web/internal/nvda/browsemode"
)

const instructions = `A screen reader (a port of NVDA) on a real Chromium page. Use it to experience a website as a blind keyboard user does.

Start with navigate. Then use press with NVDA keys: "downArrow" reads the next line, "h" the next heading, "tab" the next control, "enter" activates, "NVDA+space" switches between browse and focus mode. Every result lists what NVDA said.
Element references such as e12 stay valid until the page is navigated; a stale reference is an error, never a guess.
To judge keyboard accessibility, use press with raw=true, or keyboard_audit: in browse mode NVDA can focus and click things the keyboard cannot reach, and such results carry an "assisted" note.
Findings marked suspected or manual-review need your judgement. Unsupported checks did not run and prove nothing.`

type server struct {
	mu   sync.Mutex
	opts browser.Options
	// life outlives single tool calls, because the browser must.
	life context.Context
	s    *engine.Session
}

// New builds the server. The browser starts with the first navigate call.
func New(life context.Context, o browser.Options, version string) (*mcp.Server, func()) {
	srv := &server{opts: o, life: life}
	m := mcp.NewServer(&mcp.Implementation{Name: "nvda-web", Version: version}, &mcp.ServerOptions{Instructions: instructions})
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true}

	add(srv, m, "navigate", "Open a URL and hear what NVDA announces.", nil, srv.navigate)
	add(srv, m, "press", "Press keys in order and hear the result of each. Uses NVDA gesture names.", nil, srv.press)
	add(srv, m, "type_text", "Type text into the focused field with real key presses.", nil, srv.typeText)
	add(srv, m, "jump", "Move the virtual cursor to the next or previous element of a type, like NVDA's single-letter keys.", nil, srv.jump)
	add(srv, m, "move_to", "Move the virtual cursor to an element and read it. Does not move keyboard focus.", nil, srv.moveTo)
	add(srv, m, "read", "Read the page as NVDA reads it line by line, without moving anything.", ro, srv.read)
	add(srv, m, "elements", "List all elements of a type with their labels, like NVDA's elements list.", ro, srv.elements)
	add(srv, m, "state", "Where the keyboard focus and the virtual cursor are, and the current mode.", ro, srv.state)
	add(srv, m, "wait", "Keep listening for delayed announcements.", nil, srv.wait)
	add(srv, m, "history", "Announcements so far, with what caused them.", ro, srv.history)
	add(srv, m, "inspect", "The accessibility tree as NVDA receives it: roles, states, attributes and HTML evidence.", ro, srv.inspect)
	add(srv, m, "audit", "Run the automated checks on the current page.", nil, srv.audit)
	add(srv, m, "keyboard_audit", "Walk the page with the Tab key and report traps, skipped controls and missing focus indicators.", nil, srv.keyboard)
	add(srv, m, "test_dialog", "Open a dialog with the keyboard and check its focus handling.", nil, srv.dialog)
	add(srv, m, "test_activation", "Operate a control with the keyboard and check that the result is announced.", nil, srv.activation)
	add(srv, m, "capabilities", "What this port reproduces exactly, approximately or not at all.", ro, srv.capabilities)
	mcp.AddTool(m, &mcp.Tool{Name: "screenshot", Description: "A picture of the viewport, or of one element.", Annotations: ro}, srv.screenshot)
	return m, srv.close
}

// add registers a tool that holds the session lock while it runs.
func add[In, Out any](s *server, m *mcp.Server, name, desc string, an *mcp.ToolAnnotations, f func(context.Context, In) (Out, error)) {
	mcp.AddTool(m, &mcp.Tool{Name: name, Description: desc, Annotations: an}, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		out, err := f(ctx, in)
		return nil, out, err
	})
}

func (s *server) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.s != nil {
		s.s.Close()
	}
}

func (s *server) session() (*engine.Session, error) {
	if s.s == nil || s.s.Reader.Tree() == nil {
		return nil, errors.New("no page is open; call navigate first")
	}
	return s.s, nil
}

func parseRef(ref string) (ax.ID, error) {
	n, err := strconv.Atoi(strings.TrimPrefix(ref, "e"))
	if err != nil || !strings.HasPrefix(ref, "e") {
		return 0, fmt.Errorf("invalid reference %q; references look like e12", ref)
	}
	return ax.ID(n), nil
}

// element resolves a reference against the current page.
func element(s *engine.Session, ref string) (ax.ID, error) {
	id, err := parseRef(ref)
	if err != nil {
		return 0, err
	}
	t := s.Reader.Tree().Source
	if t.Nodes[id] == nil && t.Elements[id] == nil {
		return 0, fmt.Errorf("%w: %s is not on the current page; use elements or inspect for fresh references", browser.ErrStale, ref)
	}
	return id, nil
}

type none struct{}

// State describes the session.
type State struct {
	URL      string `json:"url"`
	Title    string `json:"title"`
	Mode     string `json:"mode" jsonschema:"browse or focus"`
	Focus    string `json:"focus,omitempty" jsonschema:"reference of the focused element"`
	FocusIs  string `json:"focus_is,omitempty"`
	Line     string `json:"line,omitempty" jsonschema:"line at the virtual cursor"`
	Snapshot int    `json:"snapshot"`
}

func stateOf(s *engine.Session) State {
	t := s.Reader.Tree()
	st := State{URL: t.Source.URL, Title: t.Source.Title, Mode: "browse", Line: s.Reader.CurrentLine(), Snapshot: t.Source.Seq}
	if s.Reader.FocusMode() {
		st.Mode = "focus"
	}
	if f := s.Reader.Focus(); f != nil && f != t.Root {
		st.Focus, st.FocusIs = audit.Ref(f.ID), strings.TrimSpace(f.Role.String()+" "+f.Name)
	}
	return st
}

// Heard is the result of an action.
type Heard struct {
	Speech   []browsemode.Utterance `json:"speech"`
	Assisted []string               `json:"assisted,omitempty" jsonschema:"things NVDA did that the keyboard alone did not"`
	State    State                  `json:"state"`
}

func heard(s *engine.Session, trigger string) Heard {
	h := Heard{Speech: s.Drain(trigger), Assisted: s.Reader.Assisted, State: stateOf(s)}
	s.Reader.Assisted = nil
	if h.Speech == nil {
		h.Speech = []browsemode.Utterance{}
	}
	return h
}

type navigateIn struct {
	URL string `json:"url"`
}

func (s *server) navigate(ctx context.Context, in navigateIn) (Heard, error) {
	if s.s == nil {
		e, err := engine.Open(s.life, s.opts)
		if err != nil {
			return Heard{}, err
		}
		s.s = e
	}
	if err := s.s.Navigate(ctx, in.URL); err != nil {
		return Heard{}, err
	}
	return heard(s.s, "navigate "+in.URL), nil
}

type pressIn struct {
	Keys []string `json:"keys" jsonschema:"gestures such as h, tab, shift+tab, enter, escape, control+home, NVDA+space"`
	Raw  bool     `json:"raw,omitempty" jsonschema:"send the keys straight to the page, without NVDA commands"`
}

// Pressed is the result of one key.
type Pressed struct {
	Key    string                 `json:"key"`
	Speech []browsemode.Utterance `json:"speech"`
}

type pressOut struct {
	Results  []Pressed `json:"results"`
	Assisted []string  `json:"assisted,omitempty" jsonschema:"things NVDA did that the keyboard alone did not"`
	State    State     `json:"state"`
}

func (s *server) press(ctx context.Context, in pressIn) (pressOut, error) {
	e, err := s.session()
	if err != nil {
		return pressOut{}, err
	}
	out := pressOut{Results: []Pressed{}}
	for _, k := range in.Keys {
		f := e.Reader.Press
		if in.Raw {
			f = e.Reader.SendKey
		}
		if err := f(ctx, k); err != nil {
			return out, fmt.Errorf("key %q: %w", k, err)
		}
		h := heard(e, "press "+k)
		out.Results = append(out.Results, Pressed{k, h.Speech})
		out.Assisted = append(out.Assisted, h.Assisted...)
	}
	out.State = stateOf(e)
	return out, nil
}

type typeIn struct {
	Text string `json:"text"`
}

func (s *server) typeText(ctx context.Context, in typeIn) (Heard, error) {
	e, err := s.session()
	if err != nil {
		return Heard{}, err
	}
	if !e.Reader.FocusMode() {
		return Heard{}, errors.New("NVDA is in browse mode, where letters are navigation commands; move to a field and press enter first")
	}
	if err := e.Page.Type(ctx, in.Text); err != nil {
		return Heard{}, err
	}
	if err := e.Page.Settle(ctx); err != nil {
		return Heard{}, err
	}
	if err := e.Reader.Refresh(ctx); err != nil {
		return Heard{}, err
	}
	return heard(e, "type text"), nil
}

type jumpIn struct {
	Type     string `json:"type" jsonschema:"heading, heading1 to heading6, link, button, edit, formField, landmark, list, table, graphic, ..."`
	Previous bool   `json:"previous,omitempty"`
}

func (s *server) jump(ctx context.Context, in jumpIn) (Heard, error) {
	e, err := s.session()
	if err != nil {
		return Heard{}, err
	}
	if _, ok := e.Reader.Elements(in.Type); !ok && in.Type != "textParagraph" && in.Type != "notLinkBlock" {
		return Heard{}, fmt.Errorf("unknown type %q; use one of %s", in.Type, strings.Join(browsemode.ItemTypes(), ", "))
	}
	e.Reader.QuickNav(ctx, in.Type, !in.Previous)
	return heard(e, "jump "+in.Type), nil
}

type refIn struct {
	Ref string `json:"ref" jsonschema:"element reference such as e12"`
}

func (s *server) moveTo(ctx context.Context, in refIn) (Heard, error) {
	e, err := s.session()
	if err != nil {
		return Heard{}, err
	}
	id, err := element(e, in.Ref)
	if err != nil {
		return Heard{}, err
	}
	if err := e.Reader.SetCaret(ctx, id); err != nil {
		return Heard{}, err
	}
	return heard(e, "move to "+in.Ref), nil
}

type readIn struct {
	From int `json:"from,omitempty" jsonschema:"first line, starting at 0"`
	Max  int `json:"max,omitempty" jsonschema:"number of lines, 100 by default"`
}

type line struct {
	Ref  string `json:"ref"`
	Text string `json:"text"`
}

type readOut struct {
	Lines      []line   `json:"lines"`
	Total      int      `json:"total"`
	Incomplete []string `json:"incomplete,omitempty" jsonschema:"parts of the page that could not be read"`
}

func (s *server) read(_ context.Context, in readIn) (readOut, error) {
	e, err := s.session()
	if err != nil {
		return readOut{}, err
	}
	if in.Max <= 0 {
		in.Max = 100
	}
	ls, total := e.Reader.Transcript(in.From, in.Max)
	out := readOut{Lines: []line{}, Total: total, Incomplete: e.Reader.Tree().Source.Incomplete}
	for _, l := range ls {
		out.Lines = append(out.Lines, line{audit.Ref(l.ID), l.Text})
	}
	return out, nil
}

type elementsIn struct {
	Type string `json:"type" jsonschema:"heading, link, formField, landmark, button, ..."`
}

type elementOut struct {
	Ref   string `json:"ref"`
	Label string `json:"label"`
	Level string `json:"level,omitempty"`
}

type elementsOut struct {
	Elements []elementOut `json:"elements"`
}

func (s *server) elements(_ context.Context, in elementsIn) (elementsOut, error) {
	e, err := s.session()
	if err != nil {
		return elementsOut{}, err
	}
	els, ok := e.Reader.Elements(in.Type)
	if !ok {
		return elementsOut{}, fmt.Errorf("unknown type %q; use one of %s", in.Type, strings.Join(browsemode.ItemTypes(), ", "))
	}
	out := elementsOut{Elements: []elementOut{}}
	for _, x := range els {
		out.Elements = append(out.Elements, elementOut{audit.Ref(x.ID), x.Label, x.Level})
	}
	return out, nil
}

func (s *server) state(context.Context, none) (State, error) {
	e, err := s.session()
	if err != nil {
		return State{}, err
	}
	return stateOf(e), nil
}

type waitIn struct {
	MS int `json:"ms" jsonschema:"milliseconds, at most 30000"`
}

func (s *server) wait(ctx context.Context, in waitIn) (Heard, error) {
	e, err := s.session()
	if err != nil {
		return Heard{}, err
	}
	if err := e.Reader.Wait(ctx, time.Duration(min(max(in.MS, 0), 30000))*time.Millisecond); err != nil {
		return Heard{}, err
	}
	return heard(e, "wait"), nil
}

type historyIn struct {
	Last int `json:"last,omitempty" jsonschema:"number of announcements, 50 by default"`
}

type historyOut struct {
	Events []engine.Event `json:"events"`
}

func (s *server) history(_ context.Context, in historyIn) (historyOut, error) {
	e, err := s.session()
	if err != nil {
		return historyOut{}, err
	}
	if in.Last <= 0 {
		in.Last = 50
	}
	return historyOut{append([]engine.Event{}, e.History(in.Last)...)}, nil
}

type inspectIn struct {
	Ref   string `json:"ref,omitempty" jsonschema:"start here; the whole page by default"`
	Depth int    `json:"depth,omitempty" jsonschema:"levels to include, 4 by default"`
}

// NodeInfo is one accessible object.
type NodeInfo struct {
	Ref         string            `json:"ref"`
	Depth       int               `json:"depth"`
	Role        string            `json:"role"`
	Name        string            `json:"name,omitempty"`
	Value       string            `json:"value,omitempty"`
	Description string            `json:"description,omitempty"`
	States      []string          `json:"states,omitempty"`
	Attributes  map[string]string `json:"attributes,omitempty"`
	HTML        string            `json:"html,omitempty"`
	Children    int               `json:"children,omitempty"`
}

type inspectOut struct {
	Snapshot int        `json:"snapshot"`
	Nodes    []NodeInfo `json:"nodes"`
}

func (s *server) inspect(_ context.Context, in inspectIn) (inspectOut, error) {
	e, err := s.session()
	if err != nil {
		return inspectOut{}, err
	}
	t := e.Reader.Tree()
	root := t.Root
	if in.Ref != "" {
		id, err := element(e, in.Ref)
		if err != nil {
			return inspectOut{}, err
		}
		if root = t.ByID[id]; root == nil {
			return inspectOut{}, fmt.Errorf("%s is not exposed to screen readers: %s", in.Ref, t.Source.Elements[id].Snippet())
		}
	}
	if in.Depth <= 0 {
		in.Depth = 4
	}
	return inspectOut{t.Source.Seq, Describe(root, in.Depth)}, nil
}

// Describe lists an object and its descendants.
func Describe(root *ia2.Accessible, depth int) []NodeInfo {
	out := []NodeInfo{}
	var walk func(a *ia2.Accessible, d int)
	walk = func(a *ia2.Accessible, d int) {
		out = append(out, NodeInfo{Ref: audit.Ref(a.ID), Depth: d, Role: a.Role.String(), Name: a.Name, Value: a.Value, Description: a.Description,
			States: a.StateNames(), Attributes: a.Attrs, HTML: a.Node.DOM.Snippet(), Children: len(a.Children)})
		if d+1 < depth {
			for _, c := range a.Children {
				walk(c, d+1)
			}
		}
	}
	if root != nil {
		walk(root, 0)
	}
	return out
}

type auditIn struct {
	Keyboard bool `json:"keyboard,omitempty" jsonschema:"also walk the page with the Tab key"`
	Reflow   bool `json:"reflow,omitempty" jsonschema:"also check a 320 pixel wide window"`
	Axe      bool `json:"axe,omitempty" jsonschema:"also run axe-core"`
}

func (s *server) audit(ctx context.Context, in auditIn) (*audit.Report, error) {
	e, err := s.session()
	if err != nil {
		return nil, err
	}
	r, _, err := audit.Run(ctx, e, audit.Options{Keyboard: in.Keyboard, Reflow: in.Reflow, Axe: in.Axe})
	return r, errors.Join(err, e.Reader.Refresh(ctx))
}

type keyboardIn struct {
	Max int `json:"max,omitempty" jsonschema:"give up after this many tab presses, 200 by default"`
}

type keyboardOut struct {
	Stops    []audit.Stop    `json:"stops"`
	Findings []audit.Finding `json:"findings"`
}

func (s *server) keyboard(ctx context.Context, in keyboardIn) (keyboardOut, error) {
	e, err := s.session()
	if err != nil {
		return keyboardOut{}, err
	}
	stops, fs, err := audit.Keyboard(ctx, e, in.Max)
	if err != nil {
		return keyboardOut{}, err
	}
	return keyboardOut{append([]audit.Stop{}, stops...), finish(e, fs)}, e.Reader.Refresh(ctx)
}

// finish completes findings that were produced outside a report.
func finish(e *engine.Session, fs []audit.Finding) []audit.Finding {
	r := audit.Report{URL: e.Reader.Tree().Source.URL, Findings: []audit.Finding{}}
	r.Add(fs...)
	r.Sort()
	return r.Findings
}

type testOut struct {
	Speech   []string        `json:"speech"`
	Findings []audit.Finding `json:"findings"`
}

func (s *server) dialog(ctx context.Context, in refIn) (testOut, error) {
	e, err := s.session()
	if err != nil {
		return testOut{}, err
	}
	id, err := element(e, in.Ref)
	if err != nil {
		return testOut{}, err
	}
	log, fs, err := audit.Dialog(ctx, e, id)
	return testOut{append([]string{}, log...), finish(e, fs)}, err
}

type activationIn struct {
	Ref  string `json:"ref"`
	Key  string `json:"key,omitempty" jsonschema:"enter by default"`
	Wait int    `json:"wait_ms,omitempty" jsonschema:"how long to listen, 1000 by default"`
}

func (s *server) activation(ctx context.Context, in activationIn) (testOut, error) {
	e, err := s.session()
	if err != nil {
		return testOut{}, err
	}
	id, err := element(e, in.Ref)
	if err != nil {
		return testOut{}, err
	}
	if in.Key == "" {
		in.Key = "enter"
	}
	if in.Wait <= 0 {
		in.Wait = 1000
	}
	log, fs, err := audit.Activate(ctx, e, id, in.Key, time.Duration(in.Wait)*time.Millisecond)
	return testOut{append([]string{}, log...), finish(e, fs)}, err
}

type capabilitiesOut struct {
	Capabilities []ia2.Capability `json:"capabilities"`
}

func (s *server) capabilities(context.Context, none) (capabilitiesOut, error) {
	return capabilitiesOut{ia2.Capabilities}, nil
}

type screenshotIn struct {
	Ref string `json:"ref,omitempty"`
}

func (s *server) screenshot(ctx context.Context, _ *mcp.CallToolRequest, in screenshotIn) (*mcp.CallToolResult, any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.session()
	if err != nil {
		return nil, nil, err
	}
	var clip *ax.Rect
	if in.Ref != "" {
		id, err := element(e, in.Ref)
		if err != nil {
			return nil, nil, err
		}
		el := e.Reader.Tree().Source.Elements[id]
		if el == nil || el.Bounds.Empty() {
			return nil, nil, fmt.Errorf("%s has no visible box", in.Ref)
		}
		clip = &el.Bounds
	}
	png, err := e.Page.Screenshot(ctx, clip)
	if err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: png, MIMEType: "image/png"}}}, nil, nil
}
