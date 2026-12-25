// This file holds what the entity units of a program share: the stored text of a
// state with its events, the change event of a commit, the event log as a commit
// uses it.
package entity

import (
	"cmp"
	"encoding/json"
	"os"
	"slices"
	"strconv"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

// Header is the part of the state struct of every entity type that the runtime reads and writes.
type Header struct {
	Id     rlr.UUId
	Life   int64
	Events []string
	Dirty  rlr.Fields
}

// Head returns the header, which gives a state struct that embeds Header this method.
func (h *Header) Head() *Header { return h }

// State is the state struct of one entity type, whose methods the compiler generates.
type State interface {
	Head() *Header
	AppendState(b []byte, spans []rlr.Span) ([]byte, error)
	ReadState(r *rlr.Reader)
}

// publications returns the events whose texts a transaction holds.
func publications(texts []string) ([]store.Publication, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	events := make([]store.Publication, len(texts))
	for i, e := range texts {
		if err := json.Unmarshal([]byte(e), &events[i]); err != nil {
			return nil, err
		}
	}
	return events, nil
}

// Log is the event log as an entity unit uses it.
type Log interface {
	Consumed(stream string) bool
	Append(tx *store.Tx, e store.Publication) (int64, error)
	Accepted(position int64, streams ...string)
	Unknown()
}

const changedEvent = "Changed"

// changeEvent returns the event of the change stream for one committed change of an instance.
func changeEvent(name string, id rlr.UUId, version int64, gone bool, state string) store.Publication {
	payload := `{"id":"` + id.String() + `","version":` + strconv.FormatInt(version, 10) + `,"archived":` + strconv.FormatBool(gone) + `,"state":` + state + `}`
	return store.Publication{Stream: name, Event: changedEvent, Key: id.String(), Keyed: true, Payload: json.RawMessage(payload)}
}

// keyed gives each event without a declared key the identifier of the instance through which it was published.
func keyed(changes []*change) {
	for _, c := range changes {
		for i := range c.events {
			if e := &c.events[i]; !e.Keyed {
				e.Key, e.Keyed = c.id.String(), true
			}
		}
	}
}

// ordered moves the events of a transaction to its first change in the order in which the method published them.
func ordered(changes []*change) {
	var events []store.Publication
	for _, c := range changes {
		events = append(events, c.events...)
		c.events = nil
	}
	if len(events) > 0 {
		slices.SortStableFunc(events, func(a, b store.Publication) int { return cmp.Compare(a.Turn, b.Turn) })
		changes[0].events = events
	}
}

// failure returns a catalog error.
func failure(id rlr.ErrorTypeID) error { return rlr.NewError(id, nil) }

// unavailable reports a fault of the store on the diagnostic output and returns Unavailable!.
func unavailable(err error) error {
	os.Stderr.WriteString("ritchie runtime: the store failed: " + err.Error() + "\n")
	return failure(rlr.Unavailable.TypeID())
}
