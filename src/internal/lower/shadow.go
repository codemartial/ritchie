// This file renames the variables that shadow an outer name inside a handled statement,
// because the handler rewrites move statements into and out of those scopes.
package lower

import (
	"maps"

	"ritchie.dev/internal/check"
	"ritchie.dev/internal/syntax"
)

// shadows is the search for the shadowing declarations of one routine.
type shadows struct {
	taken   map[string]bool
	renamed map[local]string
}

// unshadow gives a fresh name to each variable of a routine that shadows an outer one inside a handled statement.
func unshadow(p *check.Program, fn *syntax.Func) {
	s := &shadows{taken: names(fn), renamed: map[local]string{}}
	visible := map[string]bool{}
	for _, param := range fn.Params {
		visible[param.Name] = true
	}
	s.scope(fn.Body, visible, false)
	if len(s.renamed) == 0 {
		return
	}
	syntax.Inspect(fn.Body, func(n syntax.Node) bool {
		x, ok := n.(*syntax.Name)
		if !ok || x.Module != "" || x.Owner != nil {
			return true
		}
		if to := s.renamed[local{p.Local(x), x.Name}]; to != "" {
			x.Name = to
		}
		return true
	})
}

// scope visits the declarations of one lexical scope, where visible holds the names of it and its outer scopes.
func (s *shadows) scope(root syntax.Node, visible map[string]bool, handled bool) {
	syntax.Inspect(root, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.VarTarget:
			s.declare(n, &n.Name, visible, handled)
		case *syntax.ConstDecl:
			s.declare(n, &n.Name, visible, handled)
		case *syntax.Param:
			s.declare(n, &n.Name, visible, handled)
		}
		if n == root {
			return true
		}
		switch n := n.(type) {
		case *syntax.Handled:
			if !handled {
				s.scope(n, visible, true)
				return false
			}
		case *syntax.Block, *syntax.Closure:
			s.scope(n, maps.Clone(visible), handled)
			return false
		case *syntax.IterFor:
			inner := maps.Clone(visible)
			for i := range n.Vars {
				s.declare(n, &n.Vars[i], inner, handled)
			}
			s.scope(n, inner, handled)
			return false
		case *syntax.Arm:
			inner := maps.Clone(visible)
			s.declare(n, &n.Binding, inner, handled)
			s.scope(n, inner, handled)
			return false
		}
		return true
	})
}

// declare records a declared name and replaces it by a fresh one where it shadows a visible name.
func (s *shadows) declare(decl syntax.Node, name *string, visible map[string]bool, handled bool) {
	if *name == "" || *name == syntax.Discarded {
		return
	}
	if handled && visible[*name] {
		to := fresh(s.taken, *name)
		s.renamed[local{decl, *name}] = to
		*name = to
	}
	visible[*name] = true
}
