// This file classifies a response into the outcome a caller acts on.
package mesh

// OutcomeOf is the outcome class of a response the runtime delivered.
func OutcomeOf(r Response, mutates bool) Outcome {
	switch {
	case r.Done:
		return Payload
	case r.Clean && r.Expired:
		return Lapsed
	case r.Clean:
		return Unavailable
	case !mutates:
		return NoResponse
	}
	return Unknown
}

// Outcome is the class of outcome a caller observes.
type Outcome uint8

const (
	Payload Outcome = iota
	Unavailable
	Lapsed
	NoResponse
	Unknown
)
