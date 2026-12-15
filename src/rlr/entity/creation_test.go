package entity

import (
	"testing"

	"ritchie.dev/rlr"
)

func TestCreationKeepsIdentifierAfterConflict(t *testing.T) {
	typ := counters(t)
	source, err := typ.create(nil, &counter{Name: "source"})
	if err != nil {
		t.Fatal(err)
	}
	add := func(states []any) ([]any, error) {
		states[0].(*counter).Count++
		return nil, nil
	}
	made := &Creation{}
	var ids []rlr.UUId
	out, err := typ.Establish(nil, made, "copy", []rlr.UUId{source}, []string{"count"}, Results{}, func(states []any) ([]any, error) {
		seen := states[0].(*counter).Count
		id := made.Create(&counter{Name: "copy", Count: seen})
		ids = append(ids, id)
		if len(ids) == 1 {
			if _, err := typ.Transact(nil, "add", []rlr.UUId{source}, []string{"count"}, Results{}, add); err != nil {
				t.Fatal(err)
			}
		}
		return []any{id}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != ids[1] || out[0] != ids[0] {
		t.Errorf("the executions minted %v and the method returned %v, want one identifier from two executions", ids, out)
	}
	if got := count(t, typ, ids[0]); got != 1 {
		t.Errorf("the created instance holds the count %d, want 1 from the second execution", got)
	}
}

func TestRefusedCreationInMethodStoresNothing(t *testing.T) {
	typ := counters(t)
	if _, err := typ.create(nil, &counter{Name: "taken"}); err != nil {
		t.Fatal(err)
	}
	rows := []struct {
		fact  string
		state *counter
		want  rlr.ErrorTypeID
	}{
		{"a unique value that is taken", &counter{Name: "taken"}, rlr.Duplicate.TypeID()},
		{"a state that breaks the invariant", &counter{Name: "negative", Count: -1}, rlr.Rejected.TypeID()},
	}
	for _, row := range rows {
		made := &Creation{}
		var id rlr.UUId
		_, err := typ.Establish(nil, made, "open", nil, nil, Results{}, func([]any) ([]any, error) {
			id = made.Create(row.state)
			return nil, nil
		})
		if !raised(err, row.want) {
			t.Errorf("%s: got %v", row.fact, err)
		}
		if _, err := typ.Read(id, func(any) ([]any, error) { return nil, nil }); !raised(err, rlr.NotFound.TypeID()) {
			t.Errorf("%s: a read of the instance gave %v, want NotFound!", row.fact, err)
		}
	}
}
