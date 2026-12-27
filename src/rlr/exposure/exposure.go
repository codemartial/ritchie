// Package exposure is the loopback HTTP transport over the mesh, which a program with
// resident units links.
package exposure

import (
	"bytes"
	"context"
	"errors"
	"mime"
	"net"
	"net/http"
	"sync"
	"time"

	"ritchie.dev/rlr/mesh"
)

const (
	headerTimeout = 5 * time.Second
	idleTimeout   = time.Minute
	pooledLimit   = 4 << 10
)

var bodies = sync.Pool{New: func() any { return new(bytes.Buffer) }}

// release zeroes a buffer and returns it to the pool unless a long body made it large.
func release(body *bytes.Buffer) {
	if body.Cap() > pooledLimit {
		return
	}
	body.Reset()
	spare := body.AvailableBuffer()
	clear(spare[:cap(spare)])
	bodies.Put(body)
}

// handler answers the requests of an exposure.
type handler struct{ mesh.Exposure }

// Serve listens on addr and serves the requests of an exposure until the process ends.
func Serve(x mesh.Exposure, addr string) error {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler{x}, ReadHeaderTimeout: headerTimeout, IdleTimeout: idleTimeout}
	go server.Serve(l)
	return nil
}

func (x handler) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	route, found := x.Routes[req.URL.Path]
	budget := x.Budget
	if found && x.Admit != nil {
		var own time.Duration
		if own, found = x.Admit(req.URL.Path); own > 0 {
			budget = own
		}
	}
	if budget <= 0 {
		budget = x.Runtime.EntryBudget()
	}
	if !found {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if req.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !jsonMedia(req.Header.Get("Content-Type")) {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	body := bodies.Get().(*bytes.Buffer)
	if _, err := body.ReadFrom(http.MaxBytesReader(w, req.Body, x.BodyLimit)); err != nil {
		release(body)
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		} else {
			w.WriteHeader(http.StatusBadRequest)
		}
		return
	}
	args, malformed := route.Decode(body.Bytes())
	release(body)
	var reply mesh.Reply
	if malformed != nil {
		reply = *malformed
	} else {
		r, _ := x.Runtime.Client(budget).Start(route.Locator, route.Method, route.Mutates, args).Settle(context.Background())
		reply = route.Encode(r)
	}
	if reply.ContentType != "" {
		w.Header().Set("Content-Type", reply.ContentType)
	}
	w.WriteHeader(reply.Status)
	w.Write(reply.Body)
}

// jsonMedia reports whether a content type names JSON.
func jsonMedia(ct string) bool {
	media, _, err := mime.ParseMediaType(ct)
	return err == nil && media == "application/json"
}
