package browser

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/domsnapshot"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	"nvda-web/internal/ax"
)

// computedStyles are captured for every rendered node.
var computedStyles = []string{
	"display", "visibility", "opacity", "color", "background-color", "background-image",
	"font-size", "font-weight", "font-style", "font-family", "text-align", "text-decoration-line",
	"position", "overflow-x", "overflow-y", "clip-path", "cursor",
}

func decode[T any](raw []byte) (T, error) {
	var v T
	err := json.Unmarshal(raw, &v)
	return v, err
}

// Snapshot captures the whole page, including shadow DOM and all frames.
func (p *Page) Snapshot(ctx context.Context) (*ax.Tree, error) {
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		var t *ax.Tree
		if t, err = p.snapshot(ctx); err == nil {
			return t, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// The usual cause is a navigation racing with the capture.
		if err := p.Settle(ctx); err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("capture page: %w", err)
}

func (p *Page) snapshot(ctx context.Context) (*ax.Tree, error) {
	c, done := with(ctx, p.ctx)
	defer done()
	ft, err := chromedp.Call(c, page.GetFrameTree, cdp.Empty{})
	if err != nil {
		return nil, err
	}
	if l := ft.FrameTree.Frame.LoaderID; l != p.loader {
		p.loader = l
		p.document++
		for id, f := range p.frames {
			f.cancel()
			delete(p.frames, id)
		}
	}
	p.seq++
	b := &builder{p: p, tree: &ax.Tree{
		Seq: p.seq, Document: p.document, URL: ft.FrameTree.Frame.URL + ft.FrameTree.Frame.URLFragment,
		Nodes: map[ax.ID]*ax.Node{}, Elements: map[ax.ID]*ax.Element{},
	}}
	lm, err := chromedp.Call(c, page.GetLayoutMetrics, cdp.Empty{})
	if err != nil {
		return nil, err
	}
	v := lm.CSSLayoutViewport
	b.tree.Viewport = ax.Rect{X: float64(v.PageX), Y: float64(v.PageY), W: float64(v.ClientWidth), H: float64(v.ClientHeight)}
	b.tree.Content = ax.Rect{W: lm.CSSContentSize.Width, H: lm.CSSContentSize.Height}

	root, err := b.captureTarget(c, "", ft.FrameTree)
	if err != nil {
		return nil, err
	}
	if root == nil {
		return nil, fmt.Errorf("the page has no accessibility tree yet")
	}
	b.tree.Root = root
	b.captureRemoteFrames(c, ctx)
	return b.tree, nil
}

type builder struct {
	p    *Page
	tree *ax.Tree
}

// id returns the session-stable ID for a DOM node.
func (b *builder) id(tgt target.ID, backend cdp.BackendNodeID) ax.ID {
	k := nodeKey{tgt, backend, b.p.document}
	if id, ok := b.p.ids[k]; ok {
		return id
	}
	b.p.nextID++
	b.p.ids[k] = b.p.nextID
	b.p.nodes[b.p.nextID] = k
	return b.p.nextID
}

// captureTarget reads every document that lives in one renderer process.
func (b *builder) captureTarget(c context.Context, tgt target.ID, ft *page.FrameTree) (*ax.Node, error) {
	snap, err := chromedp.Call(c, domsnapshot.CaptureSnapshot, domsnapshot.CaptureSnapshotParams{ComputedStyles: computedStyles})
	if err != nil {
		return nil, err
	}
	owners := b.buildDOM(tgt, snap)

	roots := map[cdp.FrameID]*ax.Node{}
	var visit func(f *page.FrameTree) error
	visit = func(f *page.FrameTree) error {
		res, err := chromedp.Call(c, accessibility.GetFullAXTree, accessibility.GetFullAXTreeParams{FrameID: f.Frame.ID})
		if err != nil {
			if f == ft {
				return err
			}
			// Remote frames are listed here but captured through their own target.
			return nil
		}
		roots[f.Frame.ID] = b.buildAX(tgt, string(f.Frame.ID), res.Nodes)
		b.tree.Frames = append(b.tree.Frames, ax.Frame{ID: string(f.Frame.ID), URL: f.Frame.URL, CrossOrigin: tgt != ""})
		for _, ch := range f.ChildFrames {
			if err := visit(ch); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(ft); err != nil {
		return nil, err
	}
	for frameID, root := range roots {
		if frameID == ft.Frame.ID || root == nil {
			continue
		}
		b.graft(owners[frameID], root)
	}
	return roots[ft.Frame.ID], nil
}

// graft attaches a frame's document under the accessibility node of its <iframe>.
func (b *builder) graft(owner ax.ID, root *ax.Node) {
	host := b.tree.Nodes[owner]
	if host == nil || root == nil || host == root {
		return // the iframe is hidden, so its content is not exposed
	}
	root.Parent = host
	host.Children = append(host.Children, root)
}

// captureRemoteFrames reads cross-process iframes, outermost first.
func (b *builder) captureRemoteFrames(c, ctx context.Context) {
	infos, err := chromedp.Targets(c)
	if err != nil {
		b.tree.Incomplete = append(b.tree.Incomplete, "could not list cross-origin frames: "+err.Error())
		return
	}
	known := map[string]target.ID{}
	for _, f := range b.tree.Frames {
		known[f.ID] = ""
	}
	live := map[target.ID]bool{}
	for progress := true; progress; {
		progress = false
		for _, info := range infos {
			parentTarget, ok := known[string(info.ParentFrameID)]
			if info.Type != "iframe" || live[info.TargetID] || !ok {
				continue
			}
			live[info.TargetID], progress = true, true
			if err := b.captureRemoteFrame(c, ctx, info, parentTarget, known); err != nil {
				b.tree.Incomplete = append(b.tree.Incomplete, fmt.Sprintf("cross-origin frame %s could not be read: %v", info.URL, err))
			}
		}
	}
	for id, f := range b.p.frames {
		if !live[id] {
			f.cancel()
			delete(b.p.frames, id)
		}
	}
}

func (b *builder) captureRemoteFrame(c, ctx context.Context, info *target.Info, parent target.ID, known map[string]target.ID) error {
	f := b.p.frames[info.TargetID]
	if f == nil {
		fctx, cancel := chromedp.NewContext(b.p.ctx, chromedp.WithTargetID(info.TargetID), chromedp.WithDetachOnCancel())
		f = &frameTarget{fctx, cancel}
		if _, err := chromedp.Call(fctx, accessibility.Enable, cdp.Empty{}); err != nil {
			cancel()
			return err
		}
		b.p.frames[info.TargetID] = f
	}
	fc, done := with(ctx, f.ctx)
	defer done()
	ft, err := chromedp.Call(fc, page.GetFrameTree, cdp.Empty{})
	if err != nil {
		return err
	}
	ownerCtx := c
	if parent != "" {
		ownerCtx = b.p.frames[parent].ctx
	}
	owner, err := chromedp.Call(ownerCtx, dom.GetFrameOwner, dom.GetFrameOwnerParams{FrameID: ft.FrameTree.Frame.ID})
	if err != nil {
		return err
	}
	before := len(b.tree.Frames)
	root, err := b.captureTarget(fc, info.TargetID, ft.FrameTree)
	if err != nil {
		return err
	}
	for _, fr := range b.tree.Frames[before:] {
		known[fr.ID] = info.TargetID
	}
	ownerID := b.id(parent, owner.BackendNodeID)
	if host := b.tree.Elements[ownerID]; host != nil {
		shift(root, host.Bounds.X, host.Bounds.Y)
	}
	b.graft(ownerID, root)
	return nil
}

// shift moves a subtree's geometry into page coordinates.
func shift(n *ax.Node, dx, dy float64) {
	seen := map[*ax.Element]bool{}
	var elem func(e *ax.Element)
	elem = func(e *ax.Element) {
		if seen[e] {
			return
		}
		seen[e] = true
		e.Bounds.X += dx
		e.Bounds.Y += dy
		for _, ch := range e.Children {
			elem(ch)
		}
	}
	if n != nil && n.DOM != nil {
		top := n.DOM
		for top.Parent != nil {
			top = top.Parent
		}
		elem(top)
	}
}

// buildDOM converts a DOM snapshot and returns the owner element of each child frame.
func (b *builder) buildDOM(tgt target.ID, snap domsnapshot.CaptureSnapshotResult) map[cdp.FrameID]ax.ID {
	str := func(i int64) string {
		if i < 0 || int(i) >= len(snap.Strings) {
			return ""
		}
		return snap.Strings[i]
	}
	owners := map[cdp.FrameID]ax.ID{}
	type origin struct{ x, y float64 }
	origins := make([]origin, len(snap.Documents))
	parents := make([]*ax.Element, len(snap.Documents))

	for di, d := range snap.Documents {
		n := d.Nodes
		elems := make([]*ax.Element, len(n.NodeName))
		for i := range n.NodeName {
			e := &ax.Element{Tag: strings.ToLower(str(int64(n.NodeName[i])))}
			if i < len(n.BackendNodeID) {
				e.ID = b.id(tgt, n.BackendNodeID[i])
			}
			if i < len(n.NodeType) {
				switch n.NodeType[i] {
				case 3:
					e.Text = str(int64(n.NodeValue[i]))
				case 10:
					e.Tag = "#doctype" // otherwise it is called "html" too
				}
			}
			if i < len(n.Attributes) {
				at := n.Attributes[i]
				e.Attrs = make(map[string]string, len(at)/2)
				for j := 0; j+1 < len(at); j += 2 {
					e.Attrs[str(at[j])] = str(at[j+1])
				}
			}
			if pi := n.ParentIndex[i]; pi >= 0 && int(pi) < i {
				e.Parent = elems[pi]
				elems[pi].Children = append(elems[pi].Children, e)
			}
			elems[i] = e
			b.tree.Elements[e.ID] = e
		}
		if n.ShadowRootType != nil {
			for j, i := range n.ShadowRootType.Index {
				elems[i].ShadowRoot = str(int64(n.ShadowRootType.Value[j]))
			}
		}
		if n.IsClickable != nil {
			for _, i := range n.IsClickable.Index {
				elems[i].Clickable = true
			}
		}
		o := origins[di]
		for j, i := range d.Layout.NodeIndex {
			e := elems[i]
			if e.Rendered {
				continue // anonymous boxes repeat the node; the first is the principal box
			}
			e.Rendered = true
			if bd := d.Layout.Bounds[j]; len(bd) == 4 {
				e.Bounds = ax.Rect{X: bd[0] + o.x, Y: bd[1] + o.y, W: bd[2], H: bd[3]}
			}
			st := d.Layout.Styles[j]
			e.Styles = make(map[string]string, len(st))
			for k, s := range st {
				if k < len(computedStyles) {
					e.Styles[computedStyles[k]] = str(s)
				}
			}
		}
		if di == 0 && tgt == "" {
			b.tree.DOM = elems[0]
			b.tree.Title = str(int64(d.Title))
		}
		if parents[di] != nil {
			elems[0].Parent = parents[di]
		}
		if n.ContentDocumentIndex != nil {
			for j, i := range n.ContentDocumentIndex.Index {
				ci := n.ContentDocumentIndex.Value[j]
				child := snap.Documents[ci]
				owners[cdp.FrameID(str(int64(child.FrameID)))] = elems[i].ID
				origins[ci] = origin{elems[i].Bounds.X - child.ScrollOffsetX, elems[i].Bounds.Y - child.ScrollOffsetY}
				parents[ci] = elems[i]
			}
		}
	}
	return owners
}

// buildAX converts one frame's accessibility tree and returns its root.
func (b *builder) buildAX(tgt target.ID, frame string, nodes []*accessibility.Node) *ax.Node {
	byAX := make(map[accessibility.NodeID]*ax.Node, len(nodes))
	for _, n := range nodes {
		role := strValue(n.Role)
		if role == "InlineTextBox" {
			continue // line layout; not part of the platform tree
		}
		backend := n.BackendDOMNodeID
		if backend == 0 {
			// Nodes without a DOM node (some anonymous boxes) still need a stable key.
			v, err := strconv.ParseInt(string(n.NodeID), 10, 64)
			if err != nil {
				continue
			}
			backend = cdp.BackendNodeID(-abs(v))
		}
		out := &ax.Node{
			ID: b.id(tgt, backend), Ignored: n.Ignored, Role: role, FrameID: frame,
			Props: map[string]string{}, Relations: map[string][]ax.ID{},
		}
		out.ChromeRole, _ = strconv.Atoi(strValue(n.ChromeRole))
		out.DOM = b.tree.Elements[out.ID]
		b.name(tgt, out, n.Name)
		out.Description = strValue(n.Description)
		if n.Value != nil {
			out.Value, out.HasValue = strValue(n.Value), true
		}
		for _, pr := range n.Properties {
			name := string(pr.Name)
			out.Props[name] = strValue(pr.Value)
			if pr.Value != nil {
				for _, r := range pr.Value.RelatedNodes {
					out.Relations[name] = append(out.Relations[name], b.id(tgt, r.BackendDOMNodeID))
				}
			}
		}
		byAX[n.NodeID] = out
		b.tree.Nodes[out.ID] = out
	}
	var root *ax.Node
	for _, n := range nodes {
		parent := byAX[n.NodeID]
		if parent == nil {
			continue
		}
		for _, cid := range n.ChildIDs {
			if ch := byAX[cid]; ch != nil {
				ch.Parent = parent
				parent.Children = append(parent.Children, ch)
			}
		}
		if root == nil && n.ParentID == "" {
			root = parent
		}
	}
	return root
}

// name decodes the accessible name and where it came from.
func (b *builder) name(tgt target.ID, out *ax.Node, v *accessibility.Value) {
	if v == nil {
		return
	}
	out.Name = strValue(v)
	out.HasName = out.Name != ""
	for _, s := range v.Sources {
		if s.Superseded || s.Invalid {
			continue
		}
		val := strValue(s.Value)
		if val == "" {
			// alt="" and aria-label="" deliberately name an element nothing.
			if s.AttributeValue != nil && strValue(s.AttributeValue) == "" && out.Name == "" && s.Attribute == "alt" {
				out.HasName, out.NameFrom = true, ax.FromExplicitEmpty
				return
			}
			continue
		}
		if out.Name == "" {
			continue
		}
		switch s.Type {
		case accessibility.ValueSourceTypeAttribute:
			out.NameFrom = ax.FromAttribute
			switch s.Attribute {
			case "title":
				out.NameFrom = ax.FromTitle
			case "value":
				out.NameFrom = ax.FromValue
			}
		case accessibility.ValueSourceTypeContents:
			out.NameFrom = ax.FromContents
		case accessibility.ValueSourceTypePlaceholder:
			out.NameFrom = ax.FromPlaceholder
		case accessibility.ValueSourceTypeRelatedElement:
			out.NameFrom = ax.FromRelatedElement
			switch s.NativeSource {
			case "figcaption", "tablecaption", "legend":
				out.NameFrom = ax.FromCaption
			case "title":
				out.NameFrom = ax.FromTitle
			}
			for _, rel := range []*accessibility.Value{s.AttributeValue, s.NativeSourceValue} {
				if rel == nil {
					continue
				}
				for _, r := range rel.RelatedNodes {
					out.LabelIDs = append(out.LabelIDs, b.id(tgt, r.BackendDOMNodeID))
				}
			}
		default:
			out.NameFrom = cmp.Or(out.NameFrom, ax.FromAttribute)
		}
		return
	}
}

// strValue flattens a CDP AX value to text: strings unquoted, everything else as JSON.
func strValue(v *accessibility.Value) string {
	if v == nil || len(v.Value) == 0 {
		return ""
	}
	raw := []byte(v.Value)
	if raw[0] == '"' {
		s, _ := decode[string](raw)
		return s
	}
	return string(raw)
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
