// Package browser drives Chromium over CDP. It knows nothing about screen readers:
// it produces ax.Tree snapshots and delivers real input events.
package browser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"

	"nvda-web/internal/ax"
)

// ErrStale is returned for references whose element is gone.
var ErrStale = errors.New("stale reference")

// Options configures how the browser is started or attached to.
type Options struct {
	// Headed shows the browser window.
	Headed bool
	// ExecPath overrides the browser binary.
	ExecPath string
	// RemoteURL attaches to a running browser (http://host:port or ws://...).
	RemoteURL string
	// UserDataDir is the profile. Empty means a fresh temporary profile.
	UserDataDir string
	// NoSandbox is needed when running as root in a container.
	NoSandbox     bool
	Width, Height int
}

// Dialog is a JavaScript dialog that the page opened.
type Dialog struct {
	Type     string `json:"type"`
	Message  string `json:"message"`
	Accepted bool   `json:"accepted"`
}

// Page is one browser tab.
type Page struct {
	ctx    context.Context
	cancel []context.CancelFunc
	opts   Options

	mu      sync.Mutex
	loading map[cdp.FrameID]bool
	dialogs []Dialog

	// Snapshot identity. Only touched by the goroutine that uses the page.
	seq      int
	document int
	loader   cdp.LoaderID
	nextID   ax.ID
	ids      map[nodeKey]ax.ID
	nodes    map[ax.ID]nodeKey
	frames   map[target.ID]*frameTarget
}

// nodeKey addresses a DOM node: backend IDs are only unique within a process.
type nodeKey struct {
	target  target.ID // "" for the page's own target
	backend cdp.BackendNodeID
	doc     int
}

// frameTarget is a cross-process iframe.
type frameTarget struct {
	ctx    context.Context
	cancel context.CancelFunc
}

// Open starts (or attaches to) a browser and opens a tab.
func Open(parent context.Context, o Options) (*Page, error) {
	if o.Width == 0 {
		o.Width, o.Height = 1280, 800
	}
	p := &Page{
		opts:    o,
		loading: map[cdp.FrameID]bool{},
		ids:     map[nodeKey]ax.ID{},
		nodes:   map[ax.ID]nodeKey{},
		frames:  map[target.ID]*frameTarget{},
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if o.RemoteURL != "" {
		ctx, cancel = remote.NewAllocator(parent, o.RemoteURL)
	} else {
		opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
		opts = append(opts, chromedp.WindowSize(o.Width, o.Height),
			// Without this, Chromium withholds parts of the accessibility tree until asked.
			chromedp.Flag("force-renderer-accessibility", true))
		if o.Headed {
			opts = append(opts, chromedp.VisibleWindow)
		}
		if o.ExecPath == "" {
			o.ExecPath = os.Getenv("NVDA_WEB_BROWSER")
		}
		if o.ExecPath != "" {
			opts = append(opts, chromedp.ExecPath(o.ExecPath))
		}
		if o.UserDataDir != "" {
			opts = append(opts, chromedp.UserDataDir(o.UserDataDir))
		}
		if o.NoSandbox || os.Getenv("NVDA_WEB_NO_SANDBOX") != "" {
			opts = append(opts, chromedp.NoSandbox)
		}
		ctx, cancel = chromedp.NewExecAllocator(parent, opts...)
	}
	p.cancel = append(p.cancel, cancel)
	p.ctx, cancel = chromedp.NewContext(ctx)
	p.cancel = append(p.cancel, cancel)

	if err := chromedp.Listen(p.ctx, p.onEvent); err != nil {
		p.Close()
		return nil, fmt.Errorf("start browser: %w", err)
	}
	if err := p.prepare(p.ctx); err != nil {
		p.Close()
		return nil, fmt.Errorf("start browser: %w", err)
	}
	if err := p.SetViewport(p.ctx, o.Width, o.Height); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

func (p *Page) prepare(ctx context.Context) error {
	if _, err := chromedp.Call(ctx, accessibility.Enable, cdp.Empty{}); err != nil {
		return err
	}
	_, err := chromedp.Call(ctx, emulation.SetFocusEmulationEnabled, emulation.SetFocusEmulationEnabledParams{Enabled: true})
	return err
}

// Close closes the tab, and the browser if this package started it.
func (p *Page) Close() {
	for i := len(p.cancel) - 1; i >= 0; i-- {
		p.cancel[i]()
	}
}

// onEvent runs on the CDP read loop and must not block.
func (p *Page) onEvent(ev any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch e := ev.(type) {
	case *page.EventFrameStartedLoading:
		p.loading[e.FrameID] = true
	case *page.EventFrameStoppedLoading:
		delete(p.loading, e.FrameID)
	case *page.EventFrameDetached:
		delete(p.loading, e.FrameID)
	case *page.EventJavascriptDialogOpening:
		// A dialog blocks the page, so it has to be answered. Only alerts and unload
		// prompts are accepted: accepting a confirm could trigger a destructive action.
		accept := e.Type == page.DialogTypeAlert || e.Type == page.DialogTypeBeforeunload
		p.dialogs = append(p.dialogs, Dialog{Type: string(e.Type), Message: e.Message, Accepted: accept})
		go chromedp.Call(p.ctx, page.HandleJavaScriptDialog, page.HandleJavaScriptDialogParams{Accept: accept})
	}
}

// TakeDialogs returns the JavaScript dialogs opened since the last call.
func (p *Page) TakeDialogs() []Dialog {
	p.mu.Lock()
	defer p.mu.Unlock()
	d := p.dialogs
	p.dialogs = nil
	return d
}

func (p *Page) isLoading() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.loading) > 0
}

// with derives a context for one operation: it carries the CDP target of base and
// ends when ctx does.
func with(ctx, base context.Context) (context.Context, context.CancelFunc) {
	c, cancel := context.WithCancel(base)
	stop := context.AfterFunc(ctx, cancel)
	return c, func() { stop(); cancel() }
}

// Navigate loads a URL and waits for it to settle.
func (p *Page) Navigate(ctx context.Context, url string) error {
	c, done := with(ctx, p.ctx)
	defer done()
	res, err := chromedp.Call(c, page.Navigate, page.NavigateParams{URL: url})
	if err != nil {
		return fmt.Errorf("navigate to %s: %w", url, err)
	}
	if res.ErrorText != "" {
		return fmt.Errorf("navigate to %s: %s", url, res.ErrorText)
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		state, err := evalValue[string](c, "document.readyState")
		if err == nil && state == "complete" && !p.isLoading() {
			return p.Settle(ctx)
		}
		if err := sleep(ctx, 50*time.Millisecond); err != nil {
			return err
		}
	}
	return fmt.Errorf("navigate to %s: page did not finish loading within 30s", url)
}

// settleJS resolves once the DOM has been quiet for a short while.
const settleJS = `new Promise(done => {
	const start = performance.now(); let last = start;
	const mo = new MutationObserver(() => { last = performance.now(); });
	mo.observe(document, {subtree: true, childList: true, characterData: true, attributes: true});
	const tick = () => {
		const now = performance.now();
		if (now - last >= 60 || now - start > 1000) { mo.disconnect(); done(true); } else setTimeout(tick, 20);
	};
	requestAnimationFrame(() => setTimeout(tick, 0));
})`

// Settle waits until navigation and DOM changes have calmed down. It gives up waiting
// after a few seconds, so pages that never stop changing still work.
func (p *Page) Settle(ctx context.Context) error {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		c, done := with(ctx, p.ctx)
		tc, cancel := context.WithTimeout(c, 3*time.Second)
		_, err := chromedp.Call(tc, runtime.Evaluate, runtime.EvaluateParams{Expression: settleJS, AwaitPromise: ptr(true)})
		cancel()
		done()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// An error means the document went away underneath us: go round again.
		if err == nil && !p.isLoading() {
			return nil
		}
		if err := sleep(ctx, 30*time.Millisecond); err != nil {
			return err
		}
	}
	return nil
}

// SetViewport resizes the page.
func (p *Page) SetViewport(ctx context.Context, w, h int) error {
	c, done := with(ctx, p.ctx)
	defer done()
	_, err := chromedp.Call(c, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
		Width: int64(w), Height: int64(h), DeviceScaleFactor: 1,
	})
	return err
}

// Viewport is the configured size.
func (p *Page) Viewport() (int, int) { return p.opts.Width, p.opts.Height }

// Screenshot captures the viewport, or a region of the page, as PNG.
func (p *Page) Screenshot(ctx context.Context, clip *ax.Rect) ([]byte, error) {
	c, done := with(ctx, p.ctx)
	defer done()
	params := page.CaptureScreenshotParams{Format: page.CaptureScreenshotFormatPng}
	if clip != nil {
		params.Clip = &page.Viewport{X: clip.X, Y: clip.Y, Width: clip.W, Height: clip.H, Scale: 1}
		params.CaptureBeyondViewport = ptr(true)
	}
	res, err := chromedp.Call(c, page.CaptureScreenshot, params)
	if err != nil {
		return nil, err
	}
	return res.Data, nil
}

// Eval runs JavaScript in the top-level document and decodes the result.
func Eval[T any](ctx context.Context, p *Page, js string) (T, error) {
	c, done := with(ctx, p.ctx)
	defer done()
	return evalValue[T](c, js)
}

func evalValue[T any](c context.Context, js string) (T, error) {
	return chromedp.Run(c, chromedp.Evaluate[T](js, chromedp.EvalAwaitPromise))
}

// resolve finds the target and backend ID behind a node.
func (p *Page) resolve(id ax.ID) (context.Context, cdp.BackendNodeID, error) {
	k, ok := p.nodes[id]
	if !ok {
		return nil, 0, fmt.Errorf("%w: e%d was never issued in this session", ErrStale, id)
	}
	if k.doc != p.document {
		return nil, 0, fmt.Errorf("%w: e%d belongs to a page that was navigated away from; take a new snapshot", ErrStale, id)
	}
	if k.backend <= 0 {
		return nil, 0, fmt.Errorf("e%d has no DOM node", id)
	}
	if k.target == "" {
		return p.ctx, k.backend, nil
	}
	f, ok := p.frames[k.target]
	if !ok {
		return nil, 0, fmt.Errorf("%w: the frame containing e%d is gone", ErrStale, id)
	}
	return f.ctx, k.backend, nil
}

func staleIfGone(id ax.ID, err error) error {
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "no node") {
		return fmt.Errorf("%w: e%d is no longer in the page", ErrStale, id)
	}
	return err
}

// callOn runs a JavaScript function with the node as `this`.
func callOn[T any](ctx context.Context, p *Page, id ax.ID, fn string) (T, error) {
	var zero T
	base, backend, err := p.resolve(id)
	if err != nil {
		return zero, err
	}
	c, done := with(ctx, base)
	defer done()
	obj, err := chromedp.Call(c, dom.ResolveNode, dom.ResolveNodeParams{BackendNodeID: backend})
	if err != nil {
		return zero, staleIfGone(id, err)
	}
	res, err := chromedp.Call(c, runtime.CallFunctionOn, runtime.CallFunctionOnParams{
		FunctionDeclaration: fn, ObjectID: obj.Object.ObjectID, ReturnByValue: ptr(true), UserGesture: ptr(true),
	})
	if err != nil {
		return zero, err
	}
	if res.ExceptionDetails != nil {
		return zero, fmt.Errorf("script error: %s", res.ExceptionDetails.Text)
	}
	if len(res.Result.Value) == 0 {
		return zero, nil
	}
	return decode[T](res.Result.Value)
}

// SetFocus moves DOM focus, as a screen reader does through IAccessible::accSelect.
// It bypasses the tab order, so keyboard audits must not use it.
func (p *Page) SetFocus(ctx context.Context, id ax.ID) error {
	base, backend, err := p.resolve(id)
	if err != nil {
		return err
	}
	c, done := with(ctx, base)
	defer done()
	_, err = chromedp.Call(c, dom.Focus, dom.FocusParams{BackendNodeID: backend})
	return staleIfGone(id, err)
}

// Blur removes focus from the focused element.
func (p *Page) Blur(ctx context.Context) error {
	_, err := Eval[bool](ctx, p, "(document.activeElement && document.activeElement.blur(), true)")
	return err
}

// DoAction performs the node's default action, as a screen reader does through
// IAccessibleAction::doAction. It bypasses the keyboard, so keyboard audits must not use it.
func (p *Page) DoAction(ctx context.Context, id ax.ID) error {
	_, err := callOn[any](ctx, p, id, `function() {
		const el = this.nodeType === Node.TEXT_NODE ? this.parentElement : this;
		if (el) el.click();
	}`)
	return err
}

// ScrollIntoView scrolls the node into the viewport.
func (p *Page) ScrollIntoView(ctx context.Context, id ax.ID) error {
	base, backend, err := p.resolve(id)
	if err != nil {
		return err
	}
	c, done := with(ctx, base)
	defer done()
	_, err = chromedp.Call(c, dom.ScrollIntoViewIfNeeded, dom.ScrollIntoViewIfNeededParams{BackendNodeID: backend})
	return staleIfGone(id, err)
}

func ptr[T any](v T) *T { return &v }

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
