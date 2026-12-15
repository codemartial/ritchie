// This file implements the UUId type over the UUID type of the Go standard library.
package rlr

import (
	"encoding/binary"
	"uuid"
)

// UUId is an opaque 128-bit identifier, whose text is its canonical hyphenated form.
type UUId = uuid.UUID

// UUIdFromString reads the text of a UUId and raises Malformed! for text that is not one.
func UUIdFromString(s string) (UUId, Fault) {
	u, err := uuid.Parse(s)
	if err != nil {
		return UUId{}, Malformed
	}
	return u, NoFault
}

// StringFromUUId is the canonical text of a UUId.
func StringFromUUId(u UUId) string { return u.String() }

// RandomUUId draws a version 4 UUId from a generator, so that a seeded generator yields the same identifiers on every run.
func RandomUUId(g *Random) UUId {
	var u UUId
	binary.BigEndian.PutUint64(u[:8], g.state.Uint64())
	binary.BigEndian.PutUint64(u[8:], g.state.Uint64())
	u[6] = u[6]&0x0f | 0x40
	u[8] = u[8]&0x3f | 0x80
	return u
}

// NewUUId mints a version 7 UUId, whose text sorts by its time of creation.
func NewUUId() UUId { return uuid.NewV7() }

// DecodeUUId reads the canonical text of a UUId.
func DecodeUUId(in *Tokens) (UUId, error) {
	return decodeText(in, func(text string) (UUId, error) { return uuid.Parse(text) })
}
