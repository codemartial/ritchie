package exposure

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"ritchie.dev/rlr/mesh"
)

// inline serves its one unit on the calling goroutine.
type inline struct{ unit mesh.Hosted }

func (t *inline) Locate(l mesh.Locator) (mesh.Unit, bool) { return t, l == t.unit.Locator }
func (t *inline) Telemetry() mesh.Sink                    { return t }
func (t *inline) Record(mesh.Record)                      {}
func (t *inline) Cancel(mesh.Envelope)                    {}
func (t *inline) Allocate(mesh.Envelope) mesh.Allocation {
	return mesh.Allocation{Entry: mesh.DefaultBudget, HopLoss: mesh.DefaultHopLoss}
}
func (t *inline) Invoke(req mesh.Request) mesh.Response {
	return t.unit.Serve(context.Background(), req)
}

func TestConcurrentRequestsKeepTheirBodies(t *testing.T) {
	echo := mesh.Locator{Unit: "@Echo"}
	rt := mesh.New([]mesh.UnitSpec{{Locator: echo, Handler: func(_ *mesh.Invocation, req mesh.Request) mesh.AppResponse {
		return mesh.AppResponse{Results: req.Args}
	}}}, func(units []mesh.Hosted) mesh.Realization { return &inline{units[0]} }, io.Discard)
	x := handler{mesh.Exposure{Runtime: rt, BodyLimit: 16 << 10, Routes: map[string]mesh.Route{"/echo": {
		Locator: echo,
		Method:  "run",
		Decode:  func(body []byte) ([]any, *mesh.Reply) { return []any{string(body)}, nil },
		Encode: func(r mesh.Response) mesh.Reply {
			return mesh.Reply{Status: http.StatusOK, Body: []byte(r.AppResponse.Results[0].(string))}
		},
	}}}}
	send := func(body string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/echo", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		x.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	var clients sync.WaitGroup
	for i := range 8 {
		clients.Go(func() {
			for k := range 200 {
				body := strings.Repeat(string(rune('a'+i)), 1+k*41)
				if code, got := send(body); code != http.StatusOK || got != body {
					t.Errorf("a body of %d bytes came back as status %d with %d bytes", len(body), code, len(got))
					return
				}
			}
		})
	}
	clients.Wait()
	if code, _ := send(strings.Repeat("x", 16<<10+1)); code != http.StatusRequestEntityTooLarge {
		t.Errorf("a body above the limit got status %d, want %d", code, http.StatusRequestEntityTooLarge)
	}
}

func TestReleasedBodyHoldsNoContent(t *testing.T) {
	body := bytes.NewBufferString("secret")
	content := body.Bytes()
	release(body)
	if !bytes.Equal(content, make([]byte, len(content))) {
		t.Errorf("after the release the buffer holds %q", content)
	}
}
