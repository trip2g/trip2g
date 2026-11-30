package mdloader

import (
	"slices"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

// tableCellRenderer renders table cells with goldmark's renderer, which writes
// an aligned cell's text-align into the cell's style attribute on the AST.
// The AST outlives the render (the next load reuses it), so the attributes are
// put back: otherwise every render of the note adds one more text-align.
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
	attrs := slices.Clone(node.Attributes())
	defer func() {
		node.RemoveAttributes()
		for _, attr := range attrs {
			node.SetAttribute(attr.Name, attr.Value)
		}
	}()

	return r.render(w, source, node, entering)
}
