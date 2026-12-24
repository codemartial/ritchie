// This file describes the routes that a transport exposes over the mesh.
package mesh

import "time"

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

// Exposure describes routes that a transport serves with one external trigger per request, where Admit.
type Exposure struct {
	Runtime   *Runtime
	Routes    map[string]Route
	Budget    time.Duration
	BodyLimit int64
	Admit     func(path string) (budget time.Duration, admitted bool)
}
