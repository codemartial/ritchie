// A box holds a present value behind a pointer and counts its other holders, so a copy
// takes constant time and a write copies the value only when another box holds it.
package rlr

// Box is a nullable of a struct that contains itself.
type Box[T any] struct {
	p *boxed[T]
}

// boxed is a present value with the count of its holders.
type boxed[T any] struct {
	holders
	v T
}

func (b Box[T]) payload() (any, bool) {
	if b.p == nil {
		return nil, false
	}
	return b.p.v, true
}

// Display renders a nullable in a standalone context.
func (b Box[T]) Display(module string) string { return render(b, module) }

// BoxSome is the present box holding v.
func BoxSome[T any](v T) Box[T] { return Box[T]{p: &boxed[T]{v: v}} }

// BoxNone is the absent box.
func BoxNone[T any]() Box[T] { return Box[T]{} }

// BoxOption is the box of the value of an option, or the absent box.
func BoxOption[T any](o Option[T]) Box[T] {
	if !o.ok {
		return BoxNone[T]()
	}
	return BoxSome(o.value)
}

// IsSome reports whether the box is present.
func (b Box[T]) IsSome() bool { return b.p != nil }

// IsNone reports whether the box is absent.
func (b Box[T]) IsNone() bool { return b.p == nil }

// Value is the present value, which shares the storage of its own fields with the box, read without a presence test.
func (b Box[T]) Value() T { return b.p.v }

// Ref is the location of the present value for reading, which other boxes can share.
func (b Box[T]) Ref() *T { return &b.p.v }

// Place is the location of the present value for writing, after the box takes a copy made by clone when it shares it.
func (b *Box[T]) Place(clone func(T) T) *T {
	if left := b.p; left.more != 0 {
		*b = BoxSome(clone(left.v))
		left.drop()
	}
	return &b.p.v
}

// Take returns the present value for a holder that replaces the box, copied by clone when another box or a loop has it.
func (b Box[T]) Take(clone func(T) T) T {
	if b.p.sole() {
		return b.p.v
	}
	return clone(b.p.v)
}

// Dup returns a second holder of the present value, which is a copy made by clone while a loop holds it.
func (b Box[T]) Dup(clone func(T) T) Box[T] {
	switch {
	case b.p == nil:
	case b.p.pins > 0:
		return BoxSome(clone(b.p.v))
	default:
		b.p.add()
	}
	return b
}

// Move returns the box for a new holder that replaces this one, which is a copy while a loop holds the value.
func (b Box[T]) Move(clone func(T) T) Box[T] {
	if b.p != nil && b.p.pins > 0 {
		return BoxSome(clone(b.p.v))
	}
	return b
}

// Pin adds the present value to what a loop holds.
func (b *Box[T]) Pin(h *Hold, clone func(T) T) {
	b.Place(clone)
	h.add(&b.p.holders)
}

// Share returns the box for the use of any goroutine, where share does so for its value.
func (b Box[T]) Share(share func(T) T) Box[T] {
	switch {
	case b.p == nil || b.p.more < 0:
		return b
	case b.p.pins > 0:
		b = BoxSome(share(b.p.v))
	default:
		share(b.p.v)
	}
	b.p.more = shared
	return b
}

// MapBox is the display form of a box whose payload displays through a form of its own.
func MapBox[T, U any](b Box[T], f func(T) U) Option[U] {
	if b.p == nil {
		return None[U]()
	}
	return Some(f(b.p.v))
}

// EqualBoxes reports whether two boxes are both absent, or both present with equal values.
func EqualBoxes[T any](a, b Box[T], eq func(T, T) bool) bool {
	if a.p == nil || b.p == nil {
		return a.p == b.p
	}
	return a.p == b.p || eq(a.p.v, b.p.v)
}
