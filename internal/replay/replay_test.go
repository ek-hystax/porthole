package replay_test

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ek-hystax/porthole/internal/replay"
)

const viewerRecording = `{
  "request": {
    "method": "POST",
    "url": "https://api.github.com/graphql",
    "operation": "Viewer",
    "query": ["query Viewer {", "  viewer { login }", "}"],
    "variables": {"first": 1}
  },
  "response": {"status": 200, "headers": {"Retry-After": "5"}, "body": {"data": {"viewer": {"login": "user-1"}}}}
}`

const textRecording = `{
  "request": {
    "method": "POST", "url": "https://api.github.com/graphql", "operation": "Text",
    "query": ["query Text { search(q: \"a b\") }"]
  },
  "response": {"status": 200, "body": {}}
}`

const commentRecording = `{
  "request": {
    "method": "POST", "url": "https://api.github.com/graphql", "operation": "Note",
    "query": ["query Note {", "  a # only for drafts", "  b", "}"]
  },
  "response": {"status": 200, "body": {}}
}`

const bodyRecording = `{
  "request": {"method": "POST", "url": "https://yourorg.atlassian.net/statuses", "body": {"keys": ["PROJ-1", "PROJ-2"], "fields": ["status"]}},
  "response": {"status": 200, "body": {"issues": []}}
}`

const viewerRequest = `{"operationName": "Viewer", "query": "query Viewer { viewer { login } }", "variables": {"first": 1}}`

func load(t *testing.T, recordings ...string) *replay.Transport {
	t.Helper()
	dir := t.TempDir()
	for i, text := range recordings {
		if err := os.WriteFile(filepath.Join(dir, string(rune('a'+i))+".json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	transport, err := replay.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return transport
}

type answer struct {
	status int
	header http.Header
	body   string
}

func send(t *testing.T, transport http.RoundTripper, method, url, body string) (answer, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return answer{}, err
	}
	defer resp.Body.Close()
	text, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return answer{resp.StatusCode, resp.Header, string(text)}, nil
}

func TestReplayAnswersTheRecordedRequestOnce(t *testing.T) {
	t.Parallel()
	transport := load(t, viewerRecording)
	if got := transport.Problems(); len(got) != 1 || !strings.Contains(got[0], "a.json") {
		t.Errorf("problems before the request = %q, want the unused recording", got)
	}
	got, err := send(t, transport, "POST", "https://api.github.com/graphql", viewerRequest)
	if err != nil {
		t.Fatal(err)
	}
	if got.status != 200 || got.header.Get("Retry-After") != "5" || !strings.Contains(got.body, `"user-1"`) {
		t.Errorf("got %+v, want the recorded answer", got)
	}
	if got := transport.Problems(); len(got) != 0 {
		t.Errorf("problems = %q, want none", got)
	}
	if _, err := send(t, transport, "POST", "https://api.github.com/graphql", viewerRequest); err == nil {
		t.Error("a second request got an answer from a used recording")
	}
}

func TestReplayRefusesAnyOtherRequest(t *testing.T) {
	t.Parallel()
	tests := map[string]struct{ method, url, body, want string }{
		"another field in the query": {
			"POST", "https://api.github.com/graphql",
			`{"operationName": "Viewer", "query": "query Viewer { viewer { login name } }", "variables": {"first": 1}}`,
			"the query differs from a.json",
		},
		"other white space in a quoted text": {
			"POST", "https://api.github.com/graphql",
			`{"operationName": "Text", "query": "query Text { search(q: \"a  b\") }"}`, "the query differs from b.json",
		},
		// What follows a comment on its line belongs to it: this query asks for a only.
		"a field moved into a comment": {
			"POST", "https://api.github.com/graphql",
			`{"operationName": "Note", "query": "query Note {\n  a # only for drafts b\n}"}`, "the query differs from c.json",
		},
		"another comment": {
			"POST", "https://api.github.com/graphql",
			`{"operationName": "Note", "query": "query Note {\n  a # for all\n  b\n}"}`, "the query differs from c.json",
		},
		"another variable": {
			"POST", "https://api.github.com/graphql", strings.Replace(viewerRequest, "1}", "2}", 1), "the variables differ from a.json",
		},
		"another operation": {
			"POST", "https://api.github.com/graphql", strings.ReplaceAll(viewerRequest, "Viewer", "Other"), "no recording for Other",
		},
		"another host":            {"POST", "https://example.com/graphql", viewerRequest, "no recording for Viewer"},
		"another call":            {"GET", "https://api.github.com/user", "", "no recording for GET https://api.github.com/user"},
		"a body that is not JSON": {"POST", "https://api.github.com/user", `{"a": 1`, "not JSON"},
		// Ignoring the body would match requests that differ.
		"another body": {"POST", "https://yourorg.atlassian.net/statuses", `{"fields": ["status"], "keys": ["PROJ-1", "PROJ-3"]}`, `"PROJ-3"`},
		"no body":      {"POST", "https://yourorg.atlassian.net/statuses", "", "the body differs"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			transport := load(t, viewerRecording, textRecording, commentRecording, bodyRecording)
			_, err := send(t, transport, tt.method, tt.url, tt.body)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
			// A command may treat a failed request as "no data", so it counts too.
			if got := strings.Join(transport.Problems(), "\n"); !strings.Contains(got, tt.want) {
				t.Errorf("problems = %q, want them to contain %q", got, tt.want)
			}
		})
	}
}

func TestReplayAnswersARequestWithABody(t *testing.T) {
	t.Parallel()
	// The order of the keys does not matter.
	got, err := send(t, load(t, bodyRecording), "POST", "https://yourorg.atlassian.net/statuses", `{"fields": ["status"], "keys": ["PROJ-1", "PROJ-2"]}`)
	if err != nil || got.body != `{"issues": []}` {
		t.Errorf("got %+v and %v, want the recorded answer", got, err)
	}
}

// Another layout of the same query is the same query, with a comment too.
func TestReplayIgnoresTheLayoutOfAQuery(t *testing.T) {
	t.Parallel()
	transport := load(t, commentRecording)
	_, err := send(t, transport, "POST", "https://api.github.com/graphql",
		`{"operationName": "Note", "query": "query Note { a   # only for drafts  \r\n\tb }"}`)
	if err != nil {
		t.Error(err)
	}
}

func TestReplayRESTAndTextAnswers(t *testing.T) {
	t.Parallel()
	transport := load(t,
		`{"request": {"method": "GET", "url": "https://api.github.com/user/teams?page=1"}, "response": {"status": 200, "body": [1]}}`,
		`{"request": {"method": "GET", "url": "https://api.github.com/user/teams?page=2"}, "response": {"status": 502, "text": "<html>"}}`)
	got, err := send(t, transport, "GET", "https://api.github.com/user/teams?page=2", "")
	if err != nil || got.status != 502 || got.body != "<html>" {
		t.Errorf("page 2 = %+v, %v", got, err)
	}
	if got, err := send(t, transport, "GET", "https://api.github.com/user/teams?page=1", ""); err != nil || got.body != "[1]" {
		t.Errorf("page 1 = %+v, %v", got, err)
	}
}

func TestLoadRejectsARecordingWithAnUnknownKey(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.json"), []byte(`{"request": {"methd": "GET"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := replay.Load(dir); err == nil || !strings.Contains(err.Error(), "a.json") {
		t.Errorf("err = %v, want one that names the file", err)
	}
	if _, err := replay.Load(filepath.Join(dir, "gone")); err == nil {
		t.Error("got no error for a directory that does not exist")
	}
}
