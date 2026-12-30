package replay

import (
	"bytes"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/ek-hystax/porthole/internal/config"
)

// Recorder is an http.RoundTripper that passes requests on and keeps a scrubbed
// copy of each one with its answer. Real data is only ever in memory.
type Recorder struct {
	next http.RoundTripper

	words map[string]bool // what the program itself writes in a request

	mu         sync.Mutex
	scrub      scrubber
	recordings []recording
	requested  [][]string // for each recording, the texts of its URL and variables
	secrets    []string   // sent in an Authorization header
	err        error      // the first request that could not be recorded
}

// NewRecorder returns a Recorder that sends requests with next. names maps real
// names to made-up ones. It must hold every real name that the recorded run
// takes from its settings, such as the repo, because requests contain them.
// Names that come from an answer get a made-up one by themselves.
//
// words are the words that the program itself writes into the address and the
// variables of a request, such as "repos", or "is" and "open" in a search. The
// recorder cannot tell such a word from a real login or a word of a title, so
// Save refuses a request with a word that is neither given here nor made up.
// Numbers and "graphql" need not be given.
//
// Save also refuses a recording when a request holds any text that an answer
// has too. When that is only a common word, map it to itself.
func NewRecorder(next http.RoundTripper, names map[string]string, words ...string) *Recorder {
	r := &Recorder{next: next, words: map[string]bool{"graphql": true}, scrub: scrubber{
		names: map[string]string{}, fakes: map[string]string{}, logins: map[string]string{}, counts: map[string]int{},
	}}
	maps.Copy(r.scrub.names, names)
	for _, word := range words {
		r.words[word] = true
	}
	return r
}

// RoundTrip sends the request and returns the real answer.
func (r *Recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	sent := req.Clone(req.Context())
	if req.Body != nil {
		defer req.Body.Close()
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, fmt.Errorf("read the request body: %w", err)
		}
		req = req.Clone(req.Context())
		req.Body = io.NopCloser(bytes.NewReader(body))
		sent.Body = io.NopCloser(bytes.NewReader(body))
	}
	resp, err := r.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read the answer: %w", err)
	}
	answer := *resp
	answer.Body = io.NopCloser(bytes.NewReader(body))

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, secret, ok := strings.Cut(sent.Header.Get("Authorization"), " "); ok {
		r.secrets = append(r.secrets, secret)
	}
	if err := r.add(sent, resp, body); err != nil && r.err == nil {
		r.err = err
	}
	return &answer, nil
}

func (r *Recorder) add(sent *http.Request, resp *http.Response, body []byte) error {
	req, err := readRequest(sent)
	if err != nil {
		return err
	}
	if req.Body != nil {
		// Nothing here scrubs such a body yet.
		return errors.New(req.name() + " has a body, and only GraphQL queries can be recorded")
	}
	// The request first: it can only hold names that are known before the answer.
	var requested []string
	req.URL = r.scrub.url(sent.URL, &requested)
	for i, line := range req.Query {
		req.Query[i] = r.scrub.text(line)
	}
	organization, _ := req.Variables["org"].(string)               // before it gets a made-up name
	for _, name := range slices.Sorted(maps.Keys(req.Variables)) { // in order, so that an error names the same word every time
		if team, ok := req.Variables[name].(string); ok && name == "team" {
			fake, known := r.scrub.knownTeam(organization, team)
			if !known {
				return fmt.Errorf("%s asks for a team that no answer has named, so there is no made-up name for it", req.name())
			}
			req.Variables[name] = fake
			requested = append(requested, fake)
			continue
		}
		req.Variables[name] = r.scrub.variable(req.Variables[name], &requested)
	}
	var answer any
	if err := json.Unmarshal(body, &answer); err != nil {
		return fmt.Errorf("the answer to %s is not JSON", req.name())
	}
	clean, err := json.Marshal(r.scrub.answer(answer), json.Deterministic(true))
	if err != nil {
		return fmt.Errorf("encode the answer to %s: %w", req.name(), err)
	}
	recorded := response{Status: resp.StatusCode, Headers: map[string]string{}, Body: clean}
	kept := []string{"Retry-After", "X-OAuth-Scopes"}
	// The client reads these two when the limit is reached. Otherwise they only
	// differ from run to run.
	if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		kept = append(kept, "X-RateLimit-Remaining", "X-RateLimit-Reset")
	}
	for _, name := range kept {
		if values := resp.Header.Values(name); len(values) > 0 {
			recorded.Headers[name] = strings.Join(values, ", ")
		}
	}
	r.recordings = append(r.recordings, recording{req, recorded})
	r.requested = append(r.requested, requested)
	return nil
}

// Save writes one file per request to dir, in place of the recordings that are
// there. It writes nothing when a request could not be recorded, when a real
// value is left in a recording, or when a request holds a word that nobody has
// said is harmless.
func (r *Recorder) Save(dir string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	files := map[string][]byte{}
	for i, recorded := range r.recordings {
		name := recorded.Request.Operation
		if name == "" {
			name = recorded.Request.Method
		}
		name = fmt.Sprintf("%02d-%s.json", i+1, name)
		text, err := json.Marshal(recorded, json.Deterministic(true), jsontext.WithIndent("  "))
		if err != nil {
			return fmt.Errorf("encode %s: %w", name, err)
		}
		if err := r.leak(string(text), r.requested[i]); err != nil {
			return fmt.Errorf("%s: %w. Nothing is saved", name, err)
		}
		files[name] = append(text, '\n')
	}
	old, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return fmt.Errorf("find the old recordings: %w", err)
	}
	for _, path := range old {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("remove an old recording: %w", err)
		}
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("make the directory for the recordings: %w", err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), text, 0o600); err != nil {
			return fmt.Errorf("save a recording: %w", err)
		}
	}
	return nil
}

// leak looks for real values that are still in the text of a recording.
// requested holds the parts of the request that are not program text.
func (r *Recorder) leak(text string, requested []string) error {
	for _, secret := range r.secrets {
		if secret != "" && strings.Contains(text, secret) {
			return errors.New("the token of the request is in it")
		}
	}
	if config.TokenPattern.MatchString(text) {
		return errors.New("a token is in it")
	}
	// Names are looked for everywhere. Other values of the answers can be common
	// words, so only where the program did not write the text itself. The URL is
	// encoded in the recording, so its parts are looked at apart.
	parts := strings.Join(requested, "\n")
	for where, values := range map[string][]map[string]string{
		text:  {r.scrub.names, r.scrub.logins},
		parts: {r.scrub.names, r.scrub.fakes},
	} {
		lower := strings.ToLower(where)
		for _, value := range values {
			for name := range value {
				if r.scrub.names[name] != name && replaceName(lower, strings.ToLower(name), "") != lower {
					return fmt.Errorf("the real value %q is in it. Add it to the names", name)
				}
			}
		}
	}
	// What is left in a request must be the program's own text. A login from the
	// settings that no name maps, or the words of a title, would otherwise be
	// saved as they are, since no answer has to repeat them.
	madeUp := map[string]bool{}
	for _, values := range []map[string]string{r.scrub.names, r.scrub.fakes} {
		for _, value := range values {
			for _, word := range wordPattern.FindAllString(value, -1) {
				madeUp[word] = true
			}
		}
	}
	for _, part := range requested {
		if isOffset(part) {
			continue
		}
		for _, word := range wordPattern.FindAllString(timeInText.ReplaceAllString(part, " "), -1) {
			if hasLetter(word) && !r.words[word] && !madeUp[word] {
				return fmt.Errorf("the request holds %q, which may be real. Add it to the names if it is, and to the words of the program if not", word)
			}
		}
	}
	return nil
}

var (
	// wordPattern matches what replaceName takes for one name.
	wordPattern = regexp.MustCompile(`[A-Za-z0-9_-]+`)
	// timeInText matches a time, which has letters and is no word.
	timeInText = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:Z|[+-]\d\d:\d\d)?`)
)

// isOffset says whether a text is a cursor in a list of files, which is an encoded
// number of full pages of 100. The program works these out itself, so they have to
// stay as they are.
func isOffset(text string) bool {
	decoded, err := base64.RawStdEncoding.DecodeString(text)
	if err != nil {
		return false
	}
	number, err := strconv.Atoi(string(decoded))
	return err == nil && number > 0 && number%100 == 0
}

func hasLetter(word string) bool {
	return strings.ContainsFunc(word, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' })
}

// scrubber replaces real values with made-up ones, always the same for the same
// value. What it does not know it replaces, so a new field in a query cannot
// leak.
type scrubber struct {
	names  map[string]string // given by the caller, and those of teams
	fakes  map[string]string // for whole values, by the real value
	logins map[string]string // the part of fakes that are logins
	counts map[string]int    // made-up values so far, by kind
}

// kept has the fields whose text is one of a fixed set of values.
var kept = map[string]bool{
	"__typename":        true,
	"type":              true,
	"state":             true,
	"status":            true,
	"conclusion":        true,
	"mergeable":         true,
	"mergeStateStatus":  true,
	"viewerViewedState": true,
}

// kinds says what to call the values of a field. Other text becomes "text-1",
// except for the link of a PR in a repo that has a made-up name.
var kinds = map[string]string{
	"login":       "user-",
	"title":       "PR title ",
	"headRefName": "branch-",
}

var (
	timePattern   = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$`)
	commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
	prLinkPattern = regexp.MustCompile(`^https://github\.com/([^/]+/[^/]+)(/pull/\d+)$`)
)

// answer scrubs a response body. The errors of a GraphQL answer have a path of
// field names, which a test needs. Elsewhere a path is a file name. What GitHub
// says at the top and in those errors goes through message.
func (s *scrubber) answer(body any) any {
	root, ok := body.(map[string]any)
	if !ok {
		return s.value("", body)
	}
	clean := map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(root)) { // in order, as in value
		text, isText := root[name].(string)
		switch {
		case name == "errors":
		case name == "message" && isText:
			clean[name] = s.message(text)
		default:
			clean[name] = s.value(name, root[name])
		}
	}
	list, ok := root["errors"].([]any)
	if !ok {
		return clean
	}
	cleanList := make([]any, len(list))
	for i, item := range list {
		from, ok := item.(map[string]any)
		if !ok {
			cleanList[i] = s.value("", item)
			continue
		}
		cleanItem := make(map[string]any, len(from))
		for _, name := range slices.Sorted(maps.Keys(from)) {
			text, isText := from[name].(string)
			switch {
			case name == "path":
				cleanItem[name] = from[name]
			case name == "message" && isText:
				cleanItem[name] = s.message(text)
			default:
				cleanItem[name] = s.value(name, from[name])
			}
		}
		cleanList[i] = cleanItem
	}
	clean["errors"] = cleanList
	return clean
}

// message scrubs what GitHub says when it refuses a request. The client tells a
// rate limit by these words when nothing else says so. They stay, without the
// rest of the sentence, which can hold the ID of the user.
func (s *scrubber) message(text string) string {
	switch lower := strings.ToLower(text); {
	case strings.Contains(lower, "secondary rate limit"):
		return "You have exceeded a secondary rate limit."
	case strings.Contains(lower, "api rate limit"):
		return "API rate limit exceeded."
	}
	return s.answerText("message", text)
}

// value scrubs what an answer holds under a field name.
func (s *scrubber) value(field string, value any) any {
	switch v := value.(type) {
	case map[string]any:
		clean := make(map[string]any, len(v))
		for _, name := range slices.Sorted(maps.Keys(v)) { // in order, so that the numbers do not change between runs
			clean[name] = s.value(name, v[name])
		}
		return clean
	case []any:
		clean := make([]any, len(v))
		for i, item := range v {
			clean[i] = s.value(field, item)
		}
		return clean
	case float64:
		if lower := strings.ToLower(field); lower == "id" || strings.HasSuffix(lower, "_id") || strings.HasSuffix(field, "Id") {
			return 1 // an ID of GitHub's, which leads back to the real thing
		}
		return v
	case string:
		return s.answerText(field, v)
	default: // true, false and null
		return v
	}
}

// answerText returns the made-up value for a whole text of an answer.
func (s *scrubber) answerText(field, text string) string {
	if text == "" || kept[field] || timePattern.MatchString(text) || field == "endCursor" && isOffset(text) {
		return text
	}
	if name, ok := s.names[text]; ok {
		return name
	}
	if link := prLinkPattern.FindStringSubmatch(text); link != nil {
		if repo, ok := s.names[link[1]]; ok {
			return "https://github.com/" + repo + link[2]
		}
	}
	if org, team, ok := strings.Cut(text, "/"); ok && field == "combinedSlug" {
		return s.team(org, team)
	}
	fake, ok := s.fakes[text]
	if !ok {
		kind := kinds[field]
		if commitPattern.MatchString(text) {
			s.counts["commit"]++
			fake = fmt.Sprintf("%040x", s.counts["commit"])
		} else {
			if kind == "" {
				kind = "text-"
			}
			s.counts[kind]++
			fake = fmt.Sprintf("%s%d", kind, s.counts[kind])
		}
		s.fakes[text] = fake
	}
	if field == "login" {
		s.logins[text] = fake
	}
	return fake
}

// team returns the made-up name for a team with its organization, and stores it as
// a name, because a later request can hold it inside a search. A request for the
// members of the team has the two apart, see knownTeam.
func (s *scrubber) team(org, team string) string {
	s.counts["team-"]++
	fake := fmt.Sprintf("%s/team-%d", s.answerText("login", org), s.counts["team-"])
	s.names[org+"/"+team] = fake
	return fake
}

// knownTeam returns the made-up name of a team without its organization, if an answer
// had the team. The real name is often a common word, so nothing else would notice it
// in a request.
func (s *scrubber) knownTeam(org, team string) (fake string, ok bool) {
	_, fake, ok = strings.Cut(s.names[org+"/"+team], "/")
	return fake, ok
}

// variable scrubs a variable of a query and adds the texts it ends up with to
// texts.
func (s *scrubber) variable(value any, texts *[]string) any {
	switch v := value.(type) {
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(v)) {
			v[name] = s.variable(v[name], texts)
		}
	case []any:
		for i, item := range v {
			v[i] = s.variable(item, texts)
		}
	case string:
		clean := s.requestText(v)
		*texts = append(*texts, clean)
		return clean
	}
	return value
}

// url scrubs an address, and adds its decoded parts to texts.
func (s *scrubber) url(from *url.URL, texts *[]string) string {
	clean := *from
	parts := strings.Split(s.text(from.Path), "/")
	for i, part := range parts {
		parts[i] = s.requestText(part)
	}
	clean.Path = strings.Join(parts, "/")
	*texts = append(*texts, clean.Path)
	query := from.Query()
	for _, values := range query {
		for i, value := range values {
			values[i] = s.requestText(value)
		}
		*texts = append(*texts, values...)
	}
	clean.RawQuery = query.Encode()
	return address(&clean)
}

// requestText scrubs a text that comes from the settings, from an earlier
// answer, or from the program with one of those in it.
func (s *scrubber) requestText(text string) string {
	if fake, ok := s.fakes[text]; ok {
		return fake
	}
	return s.text(text)
}

// text replaces the names and logins inside a text.
func (s *scrubber) text(text string) string {
	for _, names := range []map[string]string{s.names, s.logins} {
		// The longest first, so that owner/repo goes before owner.
		for _, name := range slices.SortedFunc(maps.Keys(names), func(a, b string) int { return len(b) - len(a) }) {
			text = replaceName(text, name, names[name])
		}
	}
	return text
}

// replaceName replaces a name where it is not a part of a longer one.
func replaceName(text, name, replacement string) string {
	if name == "" {
		return text
	}
	var b strings.Builder
	for start := 0; ; {
		i := strings.Index(text[start:], name)
		if i < 0 {
			b.WriteString(text[start:])
			return b.String()
		}
		from, to := start+i, start+i+len(name)
		b.WriteString(text[start:from])
		if from > 0 && isNamePart(text[from-1]) || to < len(text) && isNamePart(text[to]) {
			b.WriteString(name)
		} else {
			b.WriteString(replacement)
		}
		start = to
	}
}

func isNamePart(c byte) bool {
	return c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
