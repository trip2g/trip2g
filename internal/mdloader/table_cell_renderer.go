package mdloader

import (
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

// tableCellRenderer renders table cells with goldmark's renderer, which writes
// an aligned cell's text-align into the cell's style attribute on the AST.
// The AST outlives the render: the next load renders it again, and request-time
// renders of the previous snapshot read it meanwhile. So an aligned cell's
// opening tag is rendered from a copy of the cell, and the AST is never written.
type tableCellRenderer struct {
	render renderer.NodeRendererFunc
}

func newTableCellRenderer() *tableCellRenderer {
	r := &tableCellRenderer{}
	extension.NewTableHTMLRenderer().RegisterFuncs(r)
	return r
}

func (r *tableCellRenderer) Register(kind ast.NodeKind, fn renderer.NodeRendererFunc) {
	if kind == extast.KindTableCell {
		r.render = fn
	}
}

func (r *tableCellRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(extast.KindTableCell, r.renderCell)
}

func (r *tableCellRenderer) renderCell(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	cell, ok := node.(*extast.TableCell)
	if !ok || !entering || cell.Alignment == extast.AlignNone {
		return r.render(w, source, node, entering)
	}

	cellCopy := extast.NewTableCell()
	cellCopy.Alignment = cell.Alignment
	for _, attr := range cell.Attributes() {
		cellCopy.SetAttribute(attr.Name, attr.Value)
	}
	parent := ast.Node(extast.NewTableRow(nil))
	if cell.Parent() != nil && cell.Parent().Kind() == extast.KindTableHeader {
		parent = extast.NewTableHeader(extast.NewTableRow(nil))
	}
	parent.AppendChild(parent, cellCopy)

	return r.render(w, source, cellCopy, entering)
}
