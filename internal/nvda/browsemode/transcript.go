package browsemode

import (
	"nvda-web/internal/ax"
	ct "nvda-web/internal/nvda/controltypes"
	"nvda-web/internal/nvda/speech"
)

// Line is one line of a document as NVDA reads it.
type Line struct {
	ID   ax.ID  `json:"-"`
	Text string `json:"text"`
}

// Transcript reads the current document line by line, the way pressing the down arrow
// repeatedly would, without moving the cursor. It returns at most max lines from the
// given one, and the total.
func (r *Reader) Transcript(from, max int) (lines []Line, total int) {
	d := r.cur
	s := &speech.Speaker{Config: r.Config}
	for at := 0; at < d.buf.Len(); {
		start, end := d.line(r.Config, at)
		var text []string
		for _, seq := range s.Text(d.buf.Commands(start, end), speech.TextOptions{Unit: speech.UnitLine, Reason: ct.ReasonCaret}) {
			text = append(text, seq...)
		}
		if total >= from && len(lines) < max {
			l := Line{Text: speech.Join(text)}
			if n := d.buf.ControlAt(start); n != nil {
				l.ID = n.Field.ID
			}
			lines = append(lines, l)
		}
		total++
		at = end
		if end <= start {
			at = start + 1
		}
	}
	return lines, total
}

// CurrentLine reads the line at the virtual cursor without changing anything.
func (r *Reader) CurrentLine() string {
	s, e := r.cur.line(r.Config, r.cur.caret)
	sp := &speech.Speaker{Config: r.Config}
	for _, seq := range sp.Text(r.cur.buf.Commands(s, e), speech.TextOptions{Unit: speech.UnitLine, Reason: ct.ReasonCaret}) {
		return speech.Join(seq)
	}
	return ""
}
