// Package vbuf ports NVDA's virtual buffer: the flat text rendering of a web
// document that browse mode navigates.
//
// storage.go is ported from nvdaHelper/vbufBase/storage.cpp and render.go from
// nvdaHelper/vbufBackends/gecko_ia2/gecko_ia2.cpp. Offsets count code points, where
// upstream counts UTF-16 units.
package vbuf

import (
	"slices"
	"unicode"

	"nvda-web/internal/ax"
	"nvda-web/internal/ia2"
	"nvda-web/internal/nvda/textinfo"
)

// Node is a control or a run of text.
type Node struct {
	parent, prev, next, first, last *Node

	length  int
	IsBlock bool

	// Field is set on control nodes, Text on text nodes.
	Field  *textinfo.ControlField
	Text   []rune
	Format textinfo.FormatField
	// Source and SourceOffset locate text in the object it came from.
	Source       ax.ID
	SourceOffset int
}

// Accessible is the object behind a control node.
func (n *Node) Accessible() *ia2.Accessible {
	if n.Field == nil {
		return nil
	}
	return n.Field.Acc
}

// Parent is the enclosing control.
func (n *Node) Parent() *Node { return n.parent }

// Buffer is a rendered document.
type Buffer struct {
	Root *Node
	ByID map[ax.ID]*Node
	url  string
}

// Len is the length of the buffer's text.
func (b *Buffer) Len() int {
	if b == nil || b.Root == nil {
		return 0
	}
	return b.Root.length
}

// insert adds a child after prev (first when prev is nil) and updates lengths.
func (b *Buffer) insert(parent, prev, n *Node) *Node {
	n.parent, n.prev = parent, prev
	if prev != nil {
		n.next = prev.next
		prev.next = n
	} else {
		n.next = parent.first
		parent.first = n
	}
	if n.next != nil {
		n.next.prev = n
	} else {
		parent.last = n
	}
	for p := parent; p != nil; p = p.parent {
		p.length += n.length
	}
	return n
}

func isPrivate(r rune) bool {
	return r >= 0xE000 && r <= 0xF8FF || r >= 0x200B && r <= 0x200F
}

// addText ports addTextFieldNode, which strips private-use characters at the edges.
func (b *Buffer) addText(parent, prev *Node, s string) *Node {
	r := []rune(s)
	start, end := 0, len(r)
	for start < end && isPrivate(r[start]) {
		start++
	}
	for end > start && isPrivate(r[end-1]) {
		end--
	}
	return b.insert(parent, prev, &Node{Text: r[start:end], length: end - start, SourceOffset: start})
}

// Range returns the offsets a node covers.
func (n *Node) Range() (start, end int) {
	for x := n; x != nil; x = x.parent {
		for p := x.prev; p != nil; p = p.prev {
			start += p.length
		}
	}
	return start, start + n.length
}

// TextAt returns the text node containing an offset and where it starts.
func (b *Buffer) TextAt(offset int) (*Node, int) {
	if offset < 0 || offset >= b.Len() {
		return nil, 0
	}
	n, start := b.Root, 0
	for n.Field != nil {
		c := n.first
		for ; c != nil; c = c.next {
			if offset < start+c.length {
				break
			}
			start += c.length
		}
		if c == nil {
			return nil, 0
		}
		n = c
	}
	return n, start
}

// ControlAt returns the innermost control containing an offset.
func (b *Buffer) ControlAt(offset int) *Node {
	n, _ := b.TextAt(offset)
	if n == nil {
		return b.Root
	}
	return n.parent
}

// Slice returns plain text.
func (b *Buffer) Slice(start, end int) string {
	var out []rune
	b.each(start, end, func(n *Node, s, e int) { out = append(out, n.Text[s:e]...) })
	return string(out)
}

func (b *Buffer) each(start, end int, f func(n *Node, s, e int)) {
	for pos := start; pos < end; {
		n, ns := b.TextAt(pos)
		if n == nil {
			return
		}
		e := min(end, ns+n.length)
		f(n, pos-ns, e-ns)
		pos = e
	}
}

// Commands returns text with fields, ported from getTextInRange with markup.
func (b *Buffer) Commands(start, end int) []textinfo.Command {
	var out []textinfo.Command
	if b.Root == nil || start >= end {
		return nil
	}
	var walk func(n *Node, s, e int)
	walk = func(n *Node, s, e int) {
		if n.length == 0 {
			return
		}
		if n.Field == nil {
			out = append(out, textinfo.Command{Kind: textinfo.FormatChange, Format: n.Format},
				textinfo.Command{Kind: textinfo.Text, Text: string(n.Text[s:e])})
			return
		}
		out = append(out, textinfo.Command{Kind: textinfo.ControlStart, Control: n.Field})
		pos := 0
		for c := n.first; c != nil; c = c.next {
			if ce := pos + c.length; ce > s && e > pos {
				walk(c, max(s, pos)-pos, min(e-pos, c.length))
			}
			pos += c.length
		}
		out = append(out, textinfo.Command{Kind: textinfo.ControlEnd, Control: n.Field})
	}
	walk(b.Root, max(0, start), min(end, b.Len()))
	return out
}

type direction int

const (
	forward direction = iota
	back
	symmetricalBack
)

// nextInTree ports nextNodeInTree. It returns the offset change to the new node's start.
func (n *Node) nextInTree(dir direction, limit *Node) (*Node, int) {
	rel := 0
	t := n
	switch dir {
	case forward:
		if t.first != nil {
			t = t.first
			break
		}
		for t != nil && t.next == nil {
			if t = t.parent; t == limit {
				t = nil
			}
		}
		if t == nil {
			return nil, 0
		}
		rel = n.length
		t = t.next
	case back:
		switch {
		case t.prev != nil:
			if t.prev == limit {
				return nil, 0
			}
			t = t.prev
			for t.last != nil && t.last != limit {
				t = t.last
			}
			rel = -t.length
		case t.parent != nil:
			t = t.parent
		default:
			return nil, 0
		}
	case symmetricalBack:
		if t.last != nil {
			t = t.last
			rel = n.length - t.length
			break
		}
		for t != nil && t.prev == nil {
			if t = t.parent; t == limit {
				t = nil
			}
		}
		if t == nil {
			return nil, 0
		}
		t = t.prev
		rel = -t.length
	}
	if t == limit {
		return nil, 0
	}
	return t, rel
}

// Line ports getLineOffsets: the line containing an offset, limited by block
// boundaries and hard breaks, then wrapped at maxLen. A maxLen of 0 does not wrap.
func (b *Buffer) Line(offset, maxLen int, screenLayout bool) (int, int) {
	init, initStart := b.TextAt(offset)
	if init == nil {
		return offset, offset
	}
	breaks := map[int]bool{}
	var block *Node
	for block = init.parent; block != nil && !block.IsBlock; block = block.parent {
	}
	hard := func(t []rune, i int) bool {
		return t[i] == '\r' && (i+1 >= len(t) || t[i+1] != '\n') || t[i] == '\n'
	}

	lineEnd := initStart + init.length
	node, rel, start := init, offset-initStart, initStart
search:
	for node != nil {
		breaks[start], breaks[start+node.length] = true, true
		if node.length > 0 && node.first == nil {
			lineEnd = start + node.length
			space := false
			for i := rel; i < node.length; i++ {
				if hard(node.Text, i) {
					lineEnd = start + i + 1
					break search
				}
				if unicode.IsSpace(node.Text[i]) {
					space = true
				} else {
					if space {
						breaks[start+i] = true
					}
					space = false
				}
			}
		}
		next, d := node.nextInTree(forward, block)
		if next != nil && (!screenLayout && next.first != nil || next.IsBlock) {
			break
		}
		node, start, rel = next, start+d, 0
	}

	lineStart := initStart
	node, rel, start = init, offset-initStart, initStart
searchBack:
	for node != nil {
		breaks[start], breaks[start+node.length] = true, true
		if node.length > 0 && node.first == nil {
			lineStart = start
			space := false
			for i := rel - 1; i >= 0; i-- {
				if hard(node.Text, i) {
					lineStart = start + i + 1
					break searchBack
				}
				if unicode.IsSpace(node.Text[i]) {
					if !space {
						breaks[start+i+1] = true
					}
					space = true
				} else {
					space = false
				}
			}
		}
		limit := block
		if !screenLayout {
			limit = node.parent
		}
		next, d := node.nextInTree(symmetricalBack, limit)
		if next != nil && next.IsBlock {
			break
		}
		if next != nil {
			start += d
			rel = next.length
		}
		node = next
	}
	if maxLen <= 0 || lineEnd-lineStart <= maxLen {
		return lineStart, lineEnd
	}
	possible := make([]int, 0, len(breaks))
	for p := range breaks {
		possible = append(possible, p)
	}
	slices.Sort(possible)
	real := []int{lineStart}
	for i, count := lineStart, 0; i < lineEnd; i, count = i+1, count+1 {
		if count != maxLen {
			continue
		}
		if j, _ := slices.BinarySearch(possible, i+1); j > 0 && possible[j-1] > i-maxLen {
			i = possible[j-1]
		}
		real = append(real, i)
		count = 0
	}
	real = append(real, lineEnd)
	j, _ := slices.BinarySearch(real, offset+1)
	return real[j-1], real[j]
}

// Find ports findNodeByAttributes: the next or previous control that matches.
// An offset of -1 searches forward from before the start.
func (b *Buffer) Find(offset int, next bool, match func(*Node) bool) *Node {
	if b.Len() == 0 {
		return nil
	}
	var node *Node
	start := 0
	if offset < 0 {
		node = b.Root
	} else if node, start = b.TextAt(offset); node == nil {
		return nil
	}
	ok := func(n *Node) bool { return n.Field != nil && n.length > 0 && !n.Field.IsHidden && match(n) }
	dir := forward
	if !next {
		dir = back
	}
	skipped := false
	for {
		n, d := node.nextInTree(dir, nil)
		if n == nil {
			return nil
		}
		node, start = n, start+d
		if !ok(n) {
			continue
		}
		if !next && (start == offset || (!skipped && start < offset && start+n.length > offset)) {
			skipped = true
			continue
		}
		return n
	}
}

// Walk visits every control in document order.
func (b *Buffer) Walk(f func(*Node)) {
	var walk func(n *Node)
	walk = func(n *Node) {
		if n == nil || n.Field == nil {
			return
		}
		f(n)
		for c := n.first; c != nil; c = c.next {
			walk(c)
		}
	}
	walk(b.Root)
}

// Contains reports whether d is inside n.
func (n *Node) Contains(d *Node) bool {
	for d = d.parent; d != nil; d = d.parent {
		if d == n {
			return true
		}
	}
	return false
}

// Locate finds the buffer offset of a position in a text node.
func (b *Buffer) Locate(source ax.ID, offset int) int {
	found := -1
	b.each(0, b.Len(), func(n *Node, _, _ int) {
		if n.Source != source || source == 0 {
			return
		}
		start, end := n.Range()
		if at := start + offset - n.SourceOffset; found < 0 || at >= start {
			found = max(start, min(at, end))
		}
	})
	return max(found, 0)
}
