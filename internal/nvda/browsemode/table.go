package browsemode

import (
	"context"

	"nvda-web/internal/ax"
	ct "nvda-web/internal/nvda/controltypes"
	"nvda-web/internal/nvda/speech"
	"nvda-web/internal/nvda/textinfo"
)

// Table navigation, ported from NVDA source/documentBase.py.

type cell struct {
	table            ax.ID
	row, col         int
	rowSpan, colSpan int
}

// tableSelection remembers the row or column being followed, so that passing through
// a merged cell does not lose it.
type tableSelection struct {
	rows             bool // moving between rows
	lastRow, lastCol int
	row, col         int
	rowSpan, colSpan int
}

type tableMove struct {
	rows bool
	dir  string // next, previous, first, last, sayAll, speak
}

var tableMoves = map[string]tableMove{
	"control+alt+downarrow": {true, "next"}, "control+alt+uparrow": {true, "previous"},
	"control+alt+rightarrow": {false, "next"}, "control+alt+leftarrow": {false, "previous"},
	"control+alt+pageup": {true, "first"}, "control+alt+pagedown": {true, "last"},
	"control+alt+home": {false, "first"}, "control+alt+end": {false, "last"},
}

const missingCellLimit = 3

// cellAt finds the innermost table cell at an offset.
func (d *document) cellAt(at int) (cell, bool) {
	for n := d.buf.ControlAt(at); n != nil; n = n.Parent() {
		if t := n.Field.Table; t != nil && t.IsCell {
			if tn := d.buf.ByID[t.ID]; tn != nil && tn.Field.Table != nil && tn.Field.Table.Layout {
				continue
			}
			return cell{t.ID, t.Row, t.Col, t.RowSpan, t.ColSpan}, true
		}
	}
	return cell{}, false
}

// field returns the cell covering a one-based coordinate.
func (r *Reader) cellField(table ax.ID, row, col int) *textinfo.ControlField {
	t := r.tree.ByID[table]
	if t == nil || t.Table == nil || row < 1 || col < 1 {
		return nil
	}
	c := t.Table.CellAt(row-1, col-1)
	if c == nil {
		return nil
	}
	if n := r.cur.buf.ByID[c.ID]; n != nil {
		return n.Field
	}
	return nil
}

// coords applies the remembered row or column to a cell's coordinates.
func (d *document) followed(c cell, rows bool) cell {
	if s := d.table; s != nil && s.rows == rows && s.lastRow == c.row && s.lastCol == c.col {
		if rows {
			c.col, c.colSpan = s.col, s.colSpan
		} else {
			c.row, c.rowSpan = s.row, s.rowSpan
		}
	}
	return c
}

// remember stores where a movement from one cell to another ended.
func (d *document) remember(from cell, to *textinfo.TableField, rows bool) {
	s := &tableSelection{rows: rows, lastRow: to.Row, lastCol: to.Col, row: to.Row, col: to.Col, rowSpan: to.RowSpan, colSpan: to.ColSpan}
	if rows {
		s.col, s.colSpan = from.col, from.colSpan
	} else {
		s.row, s.rowSpan = from.row, from.rowSpan
	}
	d.table = s
}

// find locates the cell a movement leads to, skipping over missing cells.
func (r *Reader) find(c cell, m tableMove) *textinfo.ControlField {
	row, col, step := c.row, c.col, 1
	pos, span := &col, c.colSpan
	if m.rows {
		pos, span = &row, c.rowSpan
	}
	switch m.dir {
	case "next":
		*pos += span
	case "previous":
		step = -1
		*pos--
	case "first":
		*pos = 1
	case "last":
		step = -1
		t := r.tree.ByID[c.table].Table
		*pos = t.Cols
		if m.rows {
			*pos = t.Rows
		}
	}
	for i := 0; i < missingCellLimit && *pos > 0; i++ {
		if f := r.cellField(c.table, row, col); f != nil {
			return f
		}
		*pos += step
	}
	return nil
}

func (r *Reader) readCell(f *textinfo.ControlField, reason ct.Reason) int {
	start, end := r.cur.buf.ByID[f.ID].Range()
	format := r.Config.Format
	format.ReportTables = true
	r.speak(start, end, speech.TextOptions{Reason: reason, Format: &format})
	return start
}

func (r *Reader) tableMove(ctx context.Context, m tableMove) {
	d := r.cur
	c, ok := d.cellAt(d.caret)
	if !ok {
		r.message("Not in a table cell")
		return
	}
	c = d.followed(c, m.rows)
	f := r.find(c, m)
	if f == nil {
		r.message("Edge of table")
		if f = r.cellField(c.table, c.row, c.col); f == nil {
			return
		}
	}
	r.setCaret(ctx, r.readCell(f, ct.ReasonCaret))
	d.remember(c, f.Table, m.rows)
}

// tableReads read a whole row or column: "next" from the current cell on, moving the
// cursor; "first" from the start, leaving it where it is.
var tableReads = map[string]tableMove{
	"nvda+control+alt+downarrow": {true, "next"}, "nvda+control+alt+rightarrow": {false, "next"},
	"nvda+control+alt+uparrow": {true, "first"}, "nvda+control+alt+leftarrow": {false, "first"},
}

func (r *Reader) tableRead(ctx context.Context, m tableMove) {
	d := r.cur
	c, ok := d.cellAt(d.caret)
	if !ok {
		r.message("Not in a table cell")
		return
	}
	saved := d.table
	c = d.followed(c, m.rows)
	f := r.cellField(c.table, c.row, c.col)
	if m.dir == "first" {
		f = r.find(c, m)
	}
	for at := 0; f != nil; f = r.find(c, tableMove{m.rows, "next"}) {
		at = r.readCell(f, ct.ReasonSayAll)
		d.remember(c, f.Table, m.rows)
		t := f.Table
		next := cell{t.ID, t.Row, t.Col, t.RowSpan, t.ColSpan}
		if m.rows {
			next.col, next.colSpan = c.col, c.colSpan
		} else {
			next.row, next.rowSpan = c.row, c.rowSpan
		}
		c = next
		if m.dir == "next" {
			d.caret = at
		}
	}
	if m.dir == "first" {
		d.table = saved
	}
}
