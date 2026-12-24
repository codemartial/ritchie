// This file builds the codecs of the methods of a unit from the codecs of their
// parameters and results.
package rlr

// Param describes one parameter of a published method.
type Param struct {
	Name    string
	Decode  Decoder[any]
	Default func() any
}

// Boxed returns a decoder whose value is the value of d.
//
//go:noinline
func Boxed[T any](d Decoder[T]) Decoder[any] {
	return func(in *Tokens) (any, error) { return d(in) }
}

// Params returns the decoder of the JSON object that holds the arguments of a method.
//
//go:noinline
func Params(params ...Param) Decoder[[]any] {
	names, optional := make([]string, len(params)), make([]bool, len(params))
	for i, p := range params {
		names[i], optional[i] = p.Name, p.Default != nil
	}
	return func(in *Tokens) ([]any, error) {
		values := make([]any, len(params))
		for i, p := range params {
			if p.Default != nil {
				values[i] = p.Default()
			}
		}
		err := DecodeObject(in, names, optional, func(i int) (err error) {
			values[i], err = params[i].Decode(in)
			return err
		})
		if err != nil {
			return nil, err
		}
		return values, nil
	}
}

// Returned returns the decoder of the results of a method as a response carries them.
//
//go:noinline
func Returned(results ...Decoder[any]) Decoder[[]any] {
	return func(in *Tokens) ([]any, error) {
		values := make([]any, len(results))
		err := DecodeResults(in, len(results), func(i int) (err error) {
			values[i], err = results[i](in)
			return err
		})
		if err != nil {
			return nil, err
		}
		return values, nil
	}
}

// Shown returns a function that maps a value of type T to the value that the runtime renders for it.
//
//go:noinline
func Shown[T any](form func(T) any) func(any) any {
	return func(v any) any { return form(v.(T)) }
}

// Forms returns the function that maps the results of a method to the values that the runtime renders.
//
//go:noinline
func Forms(forms ...func(any) any) func([]any) []any {
	return func(results []any) []any {
		out := make([]any, len(forms))
		for i, form := range forms {
			if out[i] = results[i]; form != nil {
				out[i] = form(results[i])
			}
		}
		return out
	}
}
