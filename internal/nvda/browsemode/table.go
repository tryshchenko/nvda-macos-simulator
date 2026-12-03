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

func (r *Reader) tableMove(ctx context.Context, m tableMove) {
	d := r.cur
	c, ok := d.cellAt(d.caret)
	if !ok {
		r.message("Not in a table cell")
		return
	}
	if s := d.table; s != nil && s.rows == m.rows && s.lastRow == c.row && s.lastCol == c.col {
		if m.rows {
			c.col, c.colSpan = s.col, s.colSpan
		} else {
			c.row, c.rowSpan = s.row, s.rowSpan
		}
	}
	row, col, step := c.row, c.col, 1
	switch m.dir {
	case "next":
		if m.rows {
			row += c.rowSpan
		} else {
			col += c.colSpan
		}
	case "previous":
		step = -1
		if m.rows {
			row--
		} else {
			col--
		}
	case "first":
		if m.rows {
			row = 1
		} else {
			col = 1
		}
	case "last":
		step = -1
		t := r.tree.ByID[c.table].Table
		if m.rows {
			row = t.Rows
		} else {
			col = t.Cols
		}
	}
	var f *textinfo.ControlField
	for i := 0; i < missingCellLimit && f == nil && row > 0 && col > 0; i++ {
		f = r.cellField(c.table, row, col)
		if m.rows {
			row += step
		} else {
			col += step
		}
	}
	edge := f == nil
	if edge {
		r.message("Edge of table")
		if f = r.cellField(c.table, c.row, c.col); f == nil {
			return
		}
	}
	start, end := d.buf.ByID[f.ID].Range()
	format := r.Config.Format
	format.ReportTables = true
	r.speak(start, end, speech.TextOptions{Reason: ct.ReasonCaret, Format: &format})
	r.setCaret(ctx, start)
	t := f.Table
	sel := &tableSelection{rows: m.rows, lastRow: t.Row, lastCol: t.Col, row: t.Row, col: t.Col, rowSpan: t.RowSpan, colSpan: t.ColSpan}
	if m.rows {
		sel.col, sel.colSpan = c.col, c.colSpan
	} else {
		sel.row, sel.rowSpan = c.row, c.rowSpan
	}
	d.table = sel
}
