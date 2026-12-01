package spec9p

import (
	_ "embed"
)

// overlayYAML is dbx9p's x-9p for discobox's documents, keyed by
// operationId, until server.yaml carries x-9p itself.
//
//go:embed overlay.yaml
var overlayYAML []byte

// DefaultOverlay is the built-in overlay.
func DefaultOverlay() *Overlay {
	o, err := LoadOverlay(overlayYAML)
	if err != nil {
		panic(err)
	}
	return o
}

// serverYAML is a copy of discobox's server.yaml, for a server that doesn't
// serve its own document.
//
//go:generate cp ../../third_party/discobox/api/openapi/server.yaml server.yaml
//go:embed server.yaml
var serverYAML []byte

// EmbeddedServer is the built-in copy of discobox's server.yaml, indexed.
func EmbeddedServer() (*Doc, error) {
	d, err := LoadBytes("server.yaml (built in)", serverYAML)
	if err != nil {
		return nil, err
	}
	return d, d.Index()
}

// EmbeddedServerYAML is the built-in copy of discobox's server.yaml, as
// text.
func EmbeddedServerYAML() []byte { return serverYAML }
