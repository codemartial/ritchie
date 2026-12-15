// This file holds what the entity units of a program share: the stored text of a
// state with its events, the change event of a commit, the event log as a commit
// uses it, and the kept replies of requests with an idempotency key.
package entity

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"strconv"
	"strings"
	"time"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/mesh"
	"ritchie.dev/rlr/store"
)

const (
	eventsMember = `"events_":[]`
	eventsName   = "events_"
	eventsKey    = `"` + eventsName + `":`
	lifeMember   = `"life_":`
)

// withEvents returns the stored JSON text of a state with the empty member that holds the events of a transaction, which the stored text does not have, and with the lifecycle member of an active instance when the stored text has none.
func withEvents(text string) string {
	body := strings.TrimSuffix(strings.TrimSpace(text), "}")
	added := eventsMember
	if !strings.Contains(body, lifeMember) {
		added += "," + lifeMember + "0"
	}
	if strings.TrimSpace(body) == "{" {
		return "{" + added + "}"
	}
	return body + "," + added + "}"
}

// published returns the events that the JSON text of a state holds in the member of the events of a transaction, and decodes the text only when it has that member with events in it.
func published(text string) ([]store.Publication, error) {
	if !strings.Contains(text, eventsKey) || strings.HasSuffix(text, ","+eventsMember+"}") || strings.Contains(text, eventsMember+",") {
		return nil, nil
	}
	var state struct {
		Events []string `json:"events_"`
	}
	if err := json.Unmarshal([]byte(text), &state); err != nil {
		return nil, err
	}
	return publications(state.Events)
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

// Log is the event log as an entity unit uses it, where Append is called inside the write transaction of a commit and returns the position zero for an event that the log does not accept at once, and Accepted is called after that transaction has committed.
type Log interface {
	Consumed(stream string) bool
	Append(tx *store.Tx, e store.Publication) (int64, error)
	Accepted(position int64, streams ...string)
}

const changedEvent = "Changed"

// changeEvent returns the event of the change stream for one committed change of an instance, which carries its identifier, which is also the ordering key, the committed version, whether the commit archived the instance, and the fields of the committed state.
func changeEvent(name string, id rlr.UUId, version int64, state members) store.Publication {
	fields := maps.Clone(state)
	delete(fields, lifeName)
	payload := `{"id":"` + id.String() + `","version":` + strconv.FormatInt(version, 10) + `,"archived":` + strconv.FormatBool(state.life() == archived) + `,"state":` + fields.text() + `}`
	return store.Publication{Stream: name, Event: changedEvent, Key: id.String(), Payload: json.RawMessage(payload)}
}

// keyed gives each event that a transaction published through an instance the identifier of that instance as its ordering key, and reports false for an event whose declared key is not the identifier of an instance of the transaction.
func keyed(changes []*change) bool {
	ids := map[string]bool{}
	for _, c := range changes {
		ids[c.id.String()] = true
	}
	for _, c := range changes {
		for i := range c.events {
			switch e := &c.events[i]; {
			case e.Key == "":
				e.Key = c.id.String()
			case !ids[e.Key]:
				return false
			}
		}
	}
	return true
}

// Replies returns the keeper of the replies of the requests with an idempotency key in a store.
func Replies(st *store.Store) mesh.Replies { return replies{st} }

// replies keeps the replies of the requests with an idempotency key in the store.
type replies struct{ st *store.Store }

func (r replies) Reply(identity string) (mesh.Reply, bool) {
	status, media, body, found, err := r.st.Response(context.Background(), identity)
	if err != nil || !found {
		return mesh.Reply{}, false
	}
	return mesh.Reply{Status: status, ContentType: media, Body: body}, true
}

func (r replies) Keep(identity string, reply mesh.Reply) {
	if err := r.st.KeepResponse(context.Background(), identity, reply.Status, reply.ContentType, reply.Body, time.Now().UnixNano()); err != nil {
		os.Stderr.WriteString("ritchie runtime: cannot store the reply of a request: " + err.Error() + "\n")
	}
}

// failure returns a catalog error.
func failure(id rlr.ErrorTypeID) error { return rlr.NewError(id, nil) }

// unavailable reports a fault of the store on the diagnostic output and returns Unavailable!.
func unavailable(err error) error {
	os.Stderr.WriteString("ritchie runtime: the store failed: " + err.Error() + "\n")
	return failure(rlr.Unavailable.TypeID())
}
