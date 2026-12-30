// Package replay answers HTTP requests from recordings, for tests. A test gives
// a Transport to the code under test in place of the network. A Recorder makes
// the recordings.
package replay

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// recording is one request and its answer, as they are in a file.
type recording struct {
	Request  request  `json:"request"`
	Response response `json:"response"`
}

type request struct {
	Method string `json:"method"`
	URL    string `json:"url"`
	// These are for GraphQL. The query is stored line by line to keep it readable.
	Operation string         `json:"operation,omitempty"`
	Query     []string       `json:"query,omitempty"`
	Variables map[string]any `json:"variables,omitempty"`
	// Body is that of a request that is not GraphQL.
	Body any `json:"body,omitempty"`
}

type response struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    jsontext.Value    `json:"body,omitempty"`
	// Text is a body that is not JSON.
	Text string `json:"text,omitempty"`
}

// Transport is an http.RoundTripper that answers each request with the
// recording made for it. Every recording answers once, in any order. It opens
// no connection.
type Transport struct {
	mu         sync.Mutex
	recordings []*stored
	unmatched  []string
}

type stored struct {
	recording
	file string
	used bool
}

// New returns a Transport for the recordings in one or more directories. The test
// fails when it ends with a recording unused or after a request that had none.
func New(t testing.TB, dirs ...string) *Transport {
	t.Helper()
	transport, err := Load(dirs...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, problem := range transport.Problems() {
			t.Errorf("replay: %s", problem)
		}
	})
	return transport
}

// Load is New without a test that fails: the caller looks at Problems. An empty
// dir, like the zero Transport, gives one that refuses every request.
func Load(dirs ...string) (*Transport, error) {
	var t Transport
	for _, dir := range dirs {
		if err := t.load(dir); err != nil {
			return nil, err
		}
	}
	return &t, nil
}

func (t *Transport) load(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("find the recordings: %w", err)
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return fmt.Errorf("read a recording: %w", err)
		}
		s := stored{file: entry.Name()}
		if err := json.Unmarshal(data, &s.recording, json.RejectUnknownMembers(true)); err != nil {
			return fmt.Errorf("read the recording %s: %w", s.file, err)
		}
		u, err := url.Parse(s.Request.URL)
		if err != nil {
			return fmt.Errorf("read the recording %s: %w", s.file, err)
		}
		s.Request.URL = address(u)
		t.recordings = append(t.recordings, &s)
	}
	return nil
}

// Problems lists the requests that had no recording and the recordings that no
// request has used.
func (t *Transport) Problems() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	problems := slices.Clone(t.unmatched)
	for _, s := range t.recordings {
		if !s.used {
			problems = append(problems, "no request used "+s.file)
		}
	}
	return problems
}

// RoundTrip answers a request that has the same method, address, operation name
// and variables as a recording, and the same query, or the same body when it is not
// GraphQL. How a query is laid out in lines does not matter, except for where a comment
// ends, and neither does the order of URL parameters.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	got, err := readRequest(req)
	t.mu.Lock()
	defer t.mu.Unlock()
	if err == nil {
		var s *stored
		if s, err = t.find(got); err == nil {
			s.used = true
			return s.Response.toHTTP(req), nil
		}
	}
	t.unmatched = append(t.unmatched, err.Error())
	return nil, err
}

// find returns the unused recording for a request. The error says how the
// closest one differs.
func (t *Transport) find(got request) (*stored, error) {
	var difference string
	for _, s := range t.recordings {
		want := s.Request
		if s.used || got.Method != want.Method || got.URL != want.URL || got.Operation != want.Operation {
			continue
		}
		sameVariables := len(got.Variables) == 0 && len(want.Variables) == 0 || reflect.DeepEqual(got.Variables, want.Variables)
		switch {
		case collapse(got.Query) != collapse(want.Query):
			difference = fmt.Sprintf("the query differs from %s (-recorded +sent):\n%s", s.file,
				cmp.Diff(strings.Split(collapse(want.Query), " "), strings.Split(collapse(got.Query), " ")))
		case !sameVariables:
			difference = fmt.Sprintf("the variables differ from %s (-recorded +sent):\n%s", s.file, cmp.Diff(want.Variables, got.Variables))
		case !reflect.DeepEqual(got.Body, want.Body):
			difference = fmt.Sprintf("the body differs from %s (-recorded +sent):\n%s", s.file, cmp.Diff(want.Body, got.Body))
		default:
			return s, nil
		}
	}
	if difference != "" {
		return nil, fmt.Errorf("no recording for %s: %s", got.name(), difference)
	}
	return nil, fmt.Errorf("no recording for %s that is still unused", got.name())
}

// A block of text in three quotes, a text in quotes, a comment with the white
// space after it, or other white space.
var quotedOrSpace = regexp.MustCompile(`(?s)""".*?"""|"(?:[^"\\]|\\.)*"|#[^\r\n]*\s*|\s+`)

// collapse writes a query with single spaces. It leaves quoted text alone,
// where every space counts. A comment keeps the line break that ends it,
// because what follows on the same line would be a part of the comment and no
// longer of the query.
func collapse(lines []string) string {
	return strings.TrimSpace(quotedOrSpace.ReplaceAllStringFunc(strings.Join(lines, "\n"), func(match string) string {
		switch match[0] {
		case '"':
			return match
		case '#':
			end := strings.IndexAny(match, "\r\n")
			if end < 0 {
				end = len(match)
			}
			return strings.TrimRight(match[:end], " \t") + "\n"
		}
		return " "
	}))
}

// address writes a URL in one way, whatever the order and the encoding of its
// parameters.
func address(u *url.URL) string {
	same := *u
	same.RawPath = ""
	same.RawQuery = u.Query().Encode()
	return same.String()
}

func (r request) name() string {
	if r.Operation != "" {
		return r.Operation
	}
	return r.Method + " " + r.URL
}

// readRequest reads and closes the body, as a RoundTripper has to.
func readRequest(req *http.Request) (request, error) {
	r := request{Method: req.Method, URL: address(req.URL)}
	if req.Body == nil {
		return r, nil
	}
	defer req.Body.Close()
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return r, fmt.Errorf("read the request body: %w", err)
	}
	if len(body) == 0 {
		return r, nil
	}
	var query struct {
		OperationName string         `json:"operationName"`
		Query         string         `json:"query"`
		Variables     map[string]any `json:"variables"`
	}
	if err := json.Unmarshal(body, &query); err != nil || query.Query == "" {
		if err := json.Unmarshal(body, &r.Body); err != nil {
			return r, errors.New(r.name() + " has a body that is not JSON")
		}
		return r, nil
	}
	r.Operation, r.Variables = query.OperationName, query.Variables
	r.Query = strings.Split(strings.TrimSpace(query.Query), "\n")
	return r, nil
}

func (r response) toHTTP(req *http.Request) *http.Response {
	header := http.Header{}
	for name, value := range r.Headers {
		header.Set(name, value)
	}
	body := []byte(r.Body)
	if r.Text != "" {
		body = []byte(r.Text)
	}
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", r.Status, http.StatusText(r.Status)),
		StatusCode:    r.Status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        header,
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}
}
