package ia2

import (
	"strconv"

	"nvda-web/internal/ax"
)

func isTable(r ChromeRole) bool {
	return r == CRTable || r == CRGrid || r == CRTreeGrid || r == CRLayoutTable || r == CRListGrid
}

func isRow(r ChromeRole) bool { return r == CRRow || r == CRLayoutTableRow }

func isCell(r ChromeRole) bool {
	return r == CRCell || r == CRGridCell || r == CRColumnHeader || r == CRRowHeader || r == CRLayoutTableCell
}

// tables lays out the cells of a table the way AXTableInfo does.
func (b *builder) tables(t *Accessible) {
	if !isTable(t.chrome()) {
		return
	}
	t.Table = &Table{cells: map[[2]int]*Accessible{}, Layout: t.chrome() == CRLayoutTable}
	var rows []*Accessible
	var find func(p *Accessible)
	find = func(p *Accessible) {
		for _, c := range p.Children {
			switch {
			case isRow(c.chrome()):
				rows = append(rows, c)
			case isTable(c.chrome()):
			default:
				find(c)
			}
		}
	}
	find(t)
	colHeaders := map[int][]*Accessible{}
	rowHeaders := map[int][]*Accessible{}
	for ri, row := range rows {
		col := 0
		// Chromium counts ARIA column indexes per row, ignoring cells that span down from above.
		ariaCol, _ := strconv.Atoi(row.Node.DOM.Attr("aria-colindex"))
		ariaCol = max(ariaCol, 1)
		var cells func(p *Accessible)
		cells = func(p *Accessible) {
			for _, c := range p.Children {
				if !isCell(c.chrome()) {
					if !isTable(c.chrome()) {
						cells(c)
					}
					continue
				}
				for t.Table.cells[[2]int{ri, col}] != nil {
					col++
				}
				rs, cs := span(c.Node.DOM, "rowspan"), span(c.Node.DOM, "colspan")
				c.Cell = &Cell{Table: t, Row: ri, Col: col, RowSpan: rs, ColSpan: cs}
				if v, err := strconv.Atoi(c.Node.DOM.Attr("aria-colindex")); err == nil {
					ariaCol = v
				}
				c.Cell.ariaCol = ariaCol
				ariaCol += max(cs, span(c.Node.DOM, "aria-colspan"))
				for r := ri; r < min(ri+rs, len(rows)); r++ {
					for k := col; k < col+cs; k++ {
						t.Table.cells[[2]int{r, k}] = c
					}
				}
				switch c.chrome() {
				case CRColumnHeader:
					for k := col; k < col+cs; k++ {
						colHeaders[k] = append(colHeaders[k], c)
					}
				case CRRowHeader:
					for r := ri; r < ri+rs; r++ {
						rowHeaders[r] = append(rowHeaders[r], c)
					}
				}
				col += cs
				t.Table.Cols = max(t.Table.Cols, col)
			}
		}
		cells(row)
	}
	t.Table.Rows = len(rows)
	b.each(t, func(a *Accessible) {
		if c := a.Cell; c != nil && c.Table == t {
			c.ColHeaders = colHeaders[c.Col]
			c.RowHeaders = rowHeaders[c.Row]
		}
	})
}

func span(d *ax.Element, name string) int {
	if v, err := strconv.Atoi(d.Attr(name)); err == nil && v > 0 && v < 1001 {
		return v
	}
	return 1
}
