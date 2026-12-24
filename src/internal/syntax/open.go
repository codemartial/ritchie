package syntax

// Open is the type of a numeric literal while several types are possible for it.
type Open struct {
	Origin
	Of []Type
	Is Type
}

func (*Open) typ()         {}
func (*Open) Kernel() bool { return true }

func (n *Open) print(p *printer) {
	switch {
	case n.Is != nil:
		n.Is.print(p)
	case len(n.Of) > 0:
		n.Of[0].print(p)
	}
}

func (n *Open) walk(f func(Node) bool) { f(n) }
