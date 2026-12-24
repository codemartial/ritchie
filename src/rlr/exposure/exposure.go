// Package exposure is the loopback HTTP transport over the mesh, which a program with
// resident units links.
package exposure

import (
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"time"

	"ritchie.dev/rlr/mesh"
)

const (
	headerTimeout = 5 * time.Second
	idleTimeout   = time.Minute
)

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
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, x.BodyLimit))
	if err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		} else {
			w.WriteHeader(http.StatusBadRequest)
		}
		return
	}
	args, malformed := route.Decode(body)
	var reply mesh.Reply
	if malformed != nil {
		reply = *malformed
	} else {
		r, _ := x.Runtime.Client(budget).Start(route.Locator, route.Method, route.Mutates, args).Settle()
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
