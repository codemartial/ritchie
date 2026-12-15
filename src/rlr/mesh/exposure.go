// This file is the loopback HTTP transport over the mesh.
package mesh

import (
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"sync"
	"time"
)

// Reply is one HTTP response the language layer renders.
type Reply struct {
	Status      int
	ContentType string
	Body        []byte
}

// Route is one method reachable through the exposure.
type Route struct {
	Locator Locator
	Method  string
	Mutates bool
	Decode  func(body []byte) ([]any, *Reply)
	Encode  func(Response) Reply
}

// Exposure serves routes over HTTP with one external trigger per request, where Admit, when set, decides at each request whether the route of a path is served and gives the budget of the request, which is the budget of the exposure when it is not positive, Replies keeps the replies of the requests with an idempotency key, in memory when it is not set, and Busy is the reply to a request whose key belongs to a request in progress.
type Exposure struct {
	Runtime   *Runtime
	Routes    map[string]Route
	Budget    time.Duration
	BodyLimit int64
	Admit     func(path string) (budget time.Duration, admitted bool)
	Replies   Replies
	Busy      Reply
	running   *sync.Map
}

const KeyHeader = "Idempotency-Key"

// Replies keeps the reply of each completed request that carried an idempotency key in the header KeyHeader, under the identity of the request.
type Replies interface {
	Reply(identity string) (Reply, bool)
	Keep(identity string, r Reply)
}

// kept is a store of replies in the memory of the process.
type kept struct{ replies sync.Map }

func (k *kept) Reply(identity string) (Reply, bool) {
	r, found := k.replies.Load(identity)
	if !found {
		return Reply{}, false
	}
	return r.(Reply), true
}

func (k *kept) Keep(identity string, r Reply) { k.replies.LoadOrStore(identity, r) }

const (
	headerTimeout = 5 * time.Second
	idleTimeout   = time.Minute
)

// Serve listens on addr and serves requests until the process ends.
func (x Exposure) Serve(addr string) error {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	x.running = &sync.Map{}
	if x.Replies == nil {
		x.Replies = &kept{}
	}
	server := &http.Server{Handler: x, ReadHeaderTimeout: headerTimeout, IdleTimeout: idleTimeout}
	go server.Serve(l)
	return nil
}

func (x Exposure) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	route, found := x.Routes[req.URL.Path]
	budget := x.Budget
	if found && x.Admit != nil {
		var own time.Duration
		if own, found = x.Admit(req.URL.Path); own > 0 {
			budget = own
		}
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
	identity := ""
	if key := req.Header.Get(KeyHeader); key != "" && x.running != nil {
		identity = Derive("http", req.URL.Path, key)
	}
	args, malformed := route.Decode(body)
	var reply Reply
	switch {
	case malformed != nil:
		reply = *malformed
	case identity == "":
		client := x.Runtime.Trigger(budget)
		r, _ := client.Start(route.Locator, route.Method, route.Mutates, args).Settle()
		reply = route.Encode(r)
	default:
		reply = x.once(identity, func() Reply {
			client := x.Runtime.Trigger(budget)
			client.Identity = identity
			r, _ := client.Start(route.Locator, route.Method, route.Mutates, args).Settle()
			return route.Encode(r)
		})
	}
	if reply.ContentType != "" {
		w.Header().Set("Content-Type", reply.ContentType)
	}
	w.WriteHeader(reply.Status)
	w.Write(reply.Body)
}

// once returns the kept reply of the request with an identity, or executes the request and keeps its reply when the reply states a verdict, which is a status below 500, where a request whose identity belongs to a request in progress receives the busy reply without waiting.
func (x Exposure) once(identity string, execute func() Reply) Reply {
	if r, found := x.Replies.Reply(identity); found {
		return r
	}
	if _, busy := x.running.LoadOrStore(identity, true); busy {
		return x.Busy
	}
	defer x.running.Delete(identity)
	if r, found := x.Replies.Reply(identity); found {
		return r
	}
	r := execute()
	if r.Status < http.StatusInternalServerError {
		x.Replies.Keep(identity, r)
	}
	return r
}

// jsonMedia reports whether a content type names JSON.
func jsonMedia(ct string) bool {
	media, _, err := mime.ParseMediaType(ct)
	return err == nil && media == "application/json"
}
