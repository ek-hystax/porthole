package github

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	baseURL = "https://api.github.com"
	// timeout covers one call, with its body. GitHub itself gives up after 10
	// seconds.
	timeout = 30 * time.Second
	// defaultPause is how long GitHub asks to wait when it does not say.
	defaultPause = time.Minute
)

// Client sends requests to the GitHub API as one user. Several goroutines may
// use it at once.
type Client struct {
	http      *http.Client
	now       func() time.Time
	tokenName string
	scopeFix  string
	// The token is only inside these functions, so that printing a Client does
	// not print it.
	authorize func(*http.Request)
	redact    func(string) string
	classic   bool // the token is of a kind that has scopes

	mu          sync.Mutex
	pausedUntil time.Time
	pauseReason string
}

// Options is what a Client needs.
type Options struct {
	Transport http.RoundTripper
	Now       func() time.Time
	Token     string
	// TokenName is what errors call the token, such as "the token from gh".
	TokenName string
	// ScopeFix is a sentence on how to give the token another scope. It ends the
	// error about a missing one. It may be empty.
	ScopeFix string
}

// New returns a client that sends the token with every request.
func New(o Options) *Client {
	return &Client{
		http:      &http.Client{Transport: o.Transport, Timeout: timeout},
		now:       o.Now,
		tokenName: o.TokenName,
		scopeFix:  o.ScopeFix,
		authorize: func(req *http.Request) { req.Header.Set("Authorization", "Bearer "+o.Token) },
		redact: func(text string) string {
			if o.Token == "" {
				return text
			}
			return strings.ReplaceAll(text, o.Token, "(token)")
		},
		classic: strings.HasPrefix(o.Token, "ghp_") || strings.HasPrefix(o.Token, "gho_"),
	}
}

// Viewer returns the login the token belongs to.
func (c *Client) Viewer(ctx context.Context) (string, error) {
	var data struct {
		Viewer struct {
			Login string `json:"login"`
		} `json:"viewer"`
	}
	partial, err := c.GraphQL(ctx, "query Viewer { viewer { login } }", nil, &data)
	if err != nil {
		return "", err
	}
	if data.Viewer.Login == "" {
		return "", fmt.Errorf("GitHub did not say who %s belongs to: %w", c.tokenName, partial)
	}
	return data.Viewer.Login, nil
}

// QueryErrors are the errors GitHub lists in the answer to a GraphQL query.
type QueryErrors []QueryError

// QueryError is one of them.
type QueryError struct {
	Type    string `json:"type"` // such as NOT_FOUND, or empty
	Path    []any  `json:"path"` // the field without data: names and list positions
	Message string `json:"message"`
}

func (e QueryErrors) Error() string {
	messages := make([]string, len(e))
	for i, one := range e {
		messages[i] = one.Message
	}
	return cmp.Or(strings.Join(messages, "; "), "no reason given")
}

// about returns what the errors say about one field of the repo in the query, and
// whether there is an error about it at all. One without a message gives no
// reason. An error without the path of such a field, as for a rate limit, is about
// all of them. With the name of a part of the field, errors about its other parts do
// not count.
func (e QueryErrors) about(field string, part ...string) (reason string, found bool) {
	var messages []string
	for _, one := range e {
		if len(one.Path) >= 2 && one.Path[1] != field {
			continue
		}
		if len(one.Path) >= 3 && len(part) > 0 && one.Path[2] != part[0] {
			continue
		}
		found = true
		if one.Message != "" && !slices.Contains(messages, one.Message) {
			messages = append(messages, one.Message)
		}
	}
	return strings.Join(messages, "; "), found
}

var operationPattern = regexp.MustCompile(`^\s*query\s+([A-Za-z_][A-Za-z0-9_]*)`)

// GraphQL sends a query and stores its data in the value data points to. The
// query needs a name, as in "query Viewer { ... }", because errors and
// recordings go by it.
//
// An answer can hold data and errors together, when GitHub could not find a
// part of what was asked. The errors are then the first result, and the call
// did not fail. The second result means that there is no data.
//
// A rate limit that comes with data is one of those errors too. The calls after
// it then fail until the wait is over.
func (c *Client) GraphQL(ctx context.Context, query string, variables map[string]any, data any) (QueryErrors, error) {
	name := operationPattern.FindStringSubmatch(query)
	if name == nil {
		return nil, errors.New("a GraphQL query must start with the word query and a name")
	}
	body, err := json.Marshal(struct {
		OperationName string         `json:"operationName"`
		Query         string         `json:"query"`
		Variables     map[string]any `json:"variables"`
	}{name[1], query, variables})
	if err != nil {
		return nil, fmt.Errorf("encode the query %s: %w", name[1], err)
	}
	header, body, err := c.send(ctx, http.MethodPost, "/graphql", body)
	if err != nil {
		return nil, err
	}
	var answer struct {
		Data    jsontext.Value `json:"data"`
		Errors  QueryErrors    `json:"errors"`
		Message string         `json:"message"` // in place of data, for a secondary rate limit
	}
	if err := c.decode(body, &answer); err != nil {
		return nil, err
	}
	for i := range answer.Errors {
		answer.Errors[i].Message = c.redact(answer.Errors[i].Message)
	}
	limited := func(e QueryError) bool {
		return e.Type == "RATE_LIMITED" || e.Type == "RATE_LIMIT" || saysRateLimit(e.Message)
	}
	var limit error
	if saysRateLimit(answer.Message) || slices.ContainsFunc(answer.Errors, limited) {
		limit = c.pause(rateLimited, header)
	}
	if len(answer.Data) == 0 || answer.Data.Kind() == 'n' {
		switch {
		case limit != nil:
			return nil, limit
		case len(answer.Errors) > 0:
			return nil, fmt.Errorf("GitHub refused the query %s: %w", name[1], answer.Errors)
		}
		return nil, fmt.Errorf("GitHub answered the query %s without data", name[1])
	}
	if err := c.decode(answer.Data, data); err != nil {
		return nil, err
	}
	return answer.Errors, nil
}

// REST gets a path such as "/user/teams?per_page=100" and stores the answer in
// the value data points to.
func (c *Client) REST(ctx context.Context, path string, data any) error {
	_, body, err := c.send(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	return c.decode(body, data)
}

func (c *Client) decode(body []byte, data any) error {
	if err := json.Unmarshal(body, data); err != nil {
		if !jsontext.Value(body).IsValid() {
			return errors.New("GitHub sent an answer that is not valid JSON")
		}
		return fmt.Errorf("GitHub sent an answer of an unknown form: %s", c.redact(err.Error()))
	}
	return nil
}

// send sends one request and returns the answer, or an error when its status or
// headers show a problem.
func (c *Client) send(ctx context.Context, method, path string, body []byte) (http.Header, []byte, error) {
	// The slash ends the host. Without it the rest could name another server, and
	// the token would go there.
	if !strings.HasPrefix(path, "/") {
		return nil, nil, errors.New("the path of a request to GitHub must start with a slash")
	}
	if err := c.paused(); err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, nil, fmt.Errorf("make a request to GitHub: %w", err)
	}
	c.authorize(req)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "porthole")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, c.connectionError(err)
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, c.connectionError(err)
	}
	return resp.Header, answer, c.check(resp.StatusCode, resp.Header, answer)
}

// connectionError describes a call that got no complete answer.
func (c *Client) connectionError(err error) error {
	what := "cannot reach GitHub"
	if e, ok := errors.AsType[*url.Error](err); ok {
		err = e.Err
	}
	if e, ok := errors.AsType[interface {
		error
		Timeout() bool
	}](err); ok && e.Timeout() {
		what = "GitHub did not answer in time"
	}
	// A proxy may repeat the request in its error. That text has to change, so the
	// error cannot be wrapped then.
	if text := err.Error(); c.redact(text) != text {
		return fmt.Errorf("%s: %s", what, c.redact(text))
	}
	return fmt.Errorf("%s: %w", what, err)
}

func (c *Client) check(status int, header http.Header, body []byte) error {
	if status == http.StatusUnauthorized {
		return fmt.Errorf("GitHub rejected %s. It may be wrong, expired or revoked", c.tokenName)
	}
	message := ""
	if status >= 300 {
		var answer struct {
			Message string `json:"message"`
		}
		// The body of a proxy or an outage is not JSON. The status has to do then.
		if json.Unmarshal(body, &answer) == nil {
			message = c.redact(answer.Message)
		}
	}
	if status == http.StatusTooManyRequests || status == http.StatusForbidden &&
		(header.Get("Retry-After") != "" || header.Get("X-RateLimit-Remaining") == "0" || saysRateLimit(message)) {
		return c.pause(rateLimited, header)
	}
	if status >= 500 && header.Get("Retry-After") != "" {
		return c.pause(unavailable, header)
	}
	if missing := c.missingScopes(header); len(missing) > 0 {
		noun := "scope"
		if len(missing) > 1 {
			noun = "scopes"
		}
		text := fmt.Sprintf("%s lacks the %s %s. Porthole needs repo and read:org", c.tokenName, noun, strings.Join(missing, " and "))
		if c.scopeFix != "" {
			text += ". " + c.scopeFix
		}
		return errors.New(text)
	}
	if status >= 300 {
		text := strings.TrimSpace(fmt.Sprintf("%d %s", status, http.StatusText(status)))
		if message != "" {
			text += ": " + message
		}
		return &statusError{status, text}
	}
	return nil
}

// statusError is an answer with the status of an error, when nothing better is known about it.
// A rate limit and an outage that says how long to wait are no statusError, but a pause.
type statusError struct {
	status int
	text   string
}

func (e *statusError) Error() string { return "GitHub answered with " + e.text }

// missingScopes returns the scopes that the token should have and does not.
// GitHub lists the scopes in every answer to a token that has them. Fine-grained
// tokens and those of GitHub Actions have permissions instead, which GitHub does
// not list.
func (c *Client) missingScopes(header http.Header) []string {
	values := header.Values("X-OAuth-Scopes")
	if len(values) == 0 {
		return nil
	}
	scopes := strings.FieldsFunc(strings.Join(values, ","), func(r rune) bool { return r == ',' || r == ' ' })
	if len(scopes) == 0 && !c.classic {
		return nil
	}
	var missing []string
	if !slices.Contains(scopes, "repo") {
		missing = append(missing, "repo")
	}
	// GitHub leaves out a scope that a wider one includes.
	if !slices.ContainsFunc(scopes, func(s string) bool { return s == "read:org" || s == "write:org" || s == "admin:org" }) {
		missing = append(missing, "read:org")
	}
	return missing
}

func saysRateLimit(message string) bool {
	message = strings.ToLower(message)
	return strings.Contains(message, "api rate limit") || strings.Contains(message, "secondary rate limit")
}

// The reasons for a pause.
const (
	rateLimited = "GitHub's rate limit is reached"
	unavailable = "GitHub is not available"
)

// pause notes how long GitHub asks to wait, and returns the error that says so.
// Until then every call fails without a request, because GitHub may block a
// program that goes on.
func (c *Client) pause(reason string, header http.Header) error {
	now := c.now()
	until := now.Add(defaultPause)
	// GitHub gives seconds. The header may also hold a date, which a proxy in
	// front of GitHub could send.
	retryAfter := header.Get("Retry-After")
	if seconds, err := strconv.Atoi(retryAfter); err == nil {
		until = now.Add(time.Duration(seconds) * time.Second)
	} else if date, err := http.ParseTime(retryAfter); err == nil {
		until = date
	} else if header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			until = time.Unix(reset, 0)
		}
	}
	// The clocks may differ.
	if earliest := now.Add(time.Second); until.Before(earliest) {
		until = earliest
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if until.After(c.pausedUntil) {
		c.pausedUntil, c.pauseReason = until, reason
	}
	return pauseError(c.pauseReason, c.pausedUntil.Sub(now))
}

func (c *Client) paused() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if wait := c.pausedUntil.Sub(c.now()); wait > 0 {
		return pauseError(c.pauseReason, wait)
	}
	return nil
}

// Wait returns how long GitHub still asks to send nothing, rounded up to a second, or 0.
func (c *Client) Wait() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return roundUp(max(0, c.pausedUntil.Sub(c.now())))
}

func pauseError(reason string, wait time.Duration) error {
	return fmt.Errorf("%s. Try again in %s", reason, roundUp(wait))
}

// roundUp makes a wait one of whole seconds that is not too short.
func roundUp(wait time.Duration) time.Duration {
	return (wait + time.Second - 1).Truncate(time.Second)
}
