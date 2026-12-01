package spec9p

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Annot is an operation's x-9p annotation: what the conventions cannot
// decide. SPEC9P.md documents each key.
type Annot struct {
	// Exclude keeps the operation out of the tree; the value is why.
	Exclude string `yaml:"exclude,omitempty"`
	// Name renames the file, directory or verb the operation becomes.
	Name string `yaml:"name,omitempty"`
	// Key names a collection's entries: an element field, or a template of
	// fields, {a}-{b.c}, where {(kind).id} is the id field of the object
	// named by kind's value.
	Key string `yaml:"key,omitempty"`
	// Live says this event stream keeps a collection current.
	Live *Live `yaml:"live,omitempty"`
	// Poll keeps a collection or node current by fetching it this often
	// (a Go duration), while anyone watches it, or always with "always ".
	Poll string `yaml:"poll,omitempty"`
	// Lazy fetches only when a file under it is opened, never by a
	// listing, a poll or a refresh above it.
	Lazy bool `yaml:"lazy,omitempty"`
	// Log makes a listing a log file instead of a directory: "lines" for
	// one JSON object per element, or a FIELD name for the elements'
	// FIELD (base64 decoded when its format is byte) concatenated, as an
	// exec's output.
	Log string `yaml:"log,omitempty"`
	// Stream names the codec of a streaming response: sse, execstream,
	// bytes.
	Stream string `yaml:"stream,omitempty"`
	// RPC makes the operation a query file rather than a ctl verb: write
	// the arguments, read the answer on the same open.
	RPC bool `yaml:"rpc,omitempty"`
	// Write makes a write-only file whose every write is sent as this
	// body field (data for exec input).
	Write string `yaml:"write,omitempty"`
	// Tree mounts a path-addressed API as a directory tree.
	Tree *Tree `yaml:"tree,omitempty"`
	// Effect lists what the operation does beyond what it says: wakes
	// (starts a stopped or suspended sandbox), relaunches (an ended
	// terminal), destructive, grants (an approval), secret (carries a
	// secret value), slow (a large or costly answer).
	Effect []string `yaml:"effect,omitempty"`
	// Guard is a condition, FILE=VALUE[,VALUE], relative to the
	// operation's node, that must hold (read fresh) before the operation
	// runs; several are joined by "; ". On an item's GET it is the guard of
	// every operation below it with effect wakes.
	Guard string `yaml:"guard,omitempty"`
	// From says where a {param}'s entries come from when there is no
	// listing: a field of the parent (sources), or "walk" for entries that
	// exist only when named.
	From string `yaml:"from,omitempty"`
	// Ports, on an item's GET, gives the item a hand-written ports/
	// directory: the listening ports its data reports at this dotted field
	// path (runtime.agentStatus.ports), each forwardable to a loopback
	// listener over the server's tunnel (GET's path + /agent/tcp/attach, which
	// no document describes).
	Ports string `yaml:"ports,omitempty"`
	// Verbs adds ctl verbs that fill one body field each: tag k=v sets
	// setTags.k, untag k adds k to removeTags. Map of verb to field.
	Verbs map[string]string `yaml:"verbs,omitempty"`
	// Query is query parameters a listing is always fetched with: a
	// standing filter, so the directory is that part of the collection
	// (approval-requests: status=pending, the inbox). The classifier
	// refuses a name the operation has no query parameter for.
	Query map[string]string `yaml:"query,omitempty"`
	// Merge says a PUT applies only the fields it is given (a merge, as
	// discobox's UpdateSecret does), so it is mapped as a PATCH: writable
	// fields, not ctl put.
	Merge bool `yaml:"merge,omitempty"`
	// Note is said in the report.
	Note string `yaml:"note,omitempty"`
}

// Live describes an event stream that keeps a collection current.
type Live struct {
	Collection string            `yaml:"collection"`         // FS path of the collection, from the stream's node
	Data       string            `yaml:"data,omitempty"`     // schema of an event's data
	Key        string            `yaml:"key,omitempty"`      // data field naming the element
	Kinds      map[string]string `yaml:"kinds,omitempty"`    // SSE event → new|update|delete|reset
	Cursor     string            `yaml:"cursor,omitempty"`   // query parameter carrying the last id
	Complete   string            `yaml:"complete,omitempty"` // how the stream says its replay ended
	Fields     string            `yaml:"fields,omitempty"`   // whole (every event is the whole state) or partial
	Into       string            `yaml:"into,omitempty"`     // the element's subdirectory its data fills; "" for the element itself
}

// Tree describes one operation's role in a path-addressed tree.
type Tree struct {
	Root  string `yaml:"root"`            // directory name: files
	Role  string `yaml:"role"`            // list, stat, read, write, mkdir, remove, move, copy, chmod, tar-out, tar-in
	Param string `yaml:"param,omitempty"` // query parameter or body field carrying the path
}

// Overlay holds annotations for a document that does not carry them yet:
// dbx9p's copy of the x-9p keys discobox's spec will hold.
type Overlay struct {
	Ops map[string]*Annot `yaml:"operations"`
}

// LoadOverlay reads an overlay file.
func LoadOverlay(b []byte) (*Overlay, error) {
	var o Overlay
	if err := yaml.Unmarshal(b, &o); err != nil {
		return nil, fmt.Errorf("overlay: %w", err)
	}
	if o.Ops == nil {
		o.Ops = map[string]*Annot{}
	}
	return &o, nil
}

// LoadOverlayFile reads an overlay from a path.
func LoadOverlayFile(path string) (*Overlay, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return LoadOverlay(b)
}

// annotFrom decodes an x-9p value found in the document itself.
func annotFrom(v any) (*Annot, error) {
	b, err := yaml.Marshal(v)
	if err != nil {
		return nil, err
	}
	var a Annot
	if err := yaml.Unmarshal(b, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// Keys lists the annotation's keys that are set, for reports.
func (a *Annot) Keys() string {
	if a == nil {
		return ""
	}
	b, _ := yaml.Marshal(a)
	var m yaml.Node
	_ = yaml.Unmarshal(b, &m)
	return flow(&m)
}

// flow writes a YAML node in flow style, on one line.
func flow(n *yaml.Node) string {
	var set func(*yaml.Node)
	set = func(n *yaml.Node) {
		n.Style |= yaml.FlowStyle
		for _, c := range n.Content {
			set(c)
		}
	}
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	set(n)
	b, _ := yaml.Marshal(n)
	return string(trimNL(b))
}

func trimNL(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n') {
		b = b[:len(b)-1]
	}
	return b
}
