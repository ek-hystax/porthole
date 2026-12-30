// Package jira reads ticket statuses from the Jira Cloud API.
package jira

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	// gateway is where the API of every site with a cloud ID is.
	gateway = "https://api.atlassian.com/ex/jira/"
	// timeout covers the whole lookup of statuses, with the one of the cloud ID.
	timeout = 20 * time.Second
	// cloudIDTimeout is shorter, because the statuses can do without the cloud ID.
	cloudIDTimeout = 10 * time.Second
)

// Client asks the Jira of one site as one user.
type Client struct {
	http      *http.Client
	site      string
	tokenName string
	// The email and the token are only inside these functions, so that printing a Client
	// does not print them.
	authorize func(*http.Request)
	redact    func(string) string
}

// Options is what a Client needs.
type Options struct {
	Transport    http.RoundTripper
	Site         string // the address of the site, as in the config file
	Email, Token string
	// TokenName is what errors call the token, such as "the token from JIRA_API_TOKEN".
	TokenName string
}

// New returns a client. It sends no request.
func New(o Options) *Client {
	return &Client{
		http: &http.Client{
			Transport: o.Transport,
			// The API sends nobody elsewhere. A redirect leads to a page for logging in,
			// which has no statuses.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		site:      root(o.Site),
		tokenName: o.TokenName,
		authorize: func(req *http.Request) { req.SetBasicAuth(o.Email, o.Token) },
		redact: strings.NewReplacer(
			base64.StdEncoding.EncodeToString([]byte(o.Email+":"+o.Token)), "(token)", o.Token, "(token)",
		).Replace,
	}
}

// TicketURL returns the address of the page of a ticket.
func TicketURL(site, key string) string { return root(site) + "/browse/" + key }

// root returns the address of a site without what people copy along with it.
func root(site string) string {
	site = strings.TrimSuffix(strings.TrimRight(site, "/"), "/browse")
	return strings.TrimRight(site, "/")
}

// Statuses looks up the status of tickets by their keys, all with one request. Jira
// takes up to 1000 keys. A ticket that is deleted, moved to another key or hidden from
// the user is not in the result.
//
// The result can come with an error, when Jira could load only some of the tickets.
func (c *Client) Statuses(ctx context.Context, keys []string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cloudID, cloudIDErr := c.cloudID(ctx)
	base := c.site
	if cloudID != "" {
		// Some sites ignore the token at their own address, and answer as if nobody was
		// logged in.
		base = gateway + cloudID
	}
	// A search for the keys would fail as a whole when one ticket does not exist.
	body, err := json.Marshal(struct {
		Keys   []string `json:"issueIdsOrKeys"`
		Fields []string `json:"fields"`
	}{keys, []string{"status"}})
	if err != nil {
		return nil, fmt.Errorf("encode the ticket keys: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/rest/api/3/issue/bulkfetch", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("make a request to Jira: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	c.authorize(req)
	status, body, err := c.send(req)
	switch {
	case err != nil:
		return nil, err
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return nil, fmt.Errorf("%s was rejected by Jira. It may be wrong or expired, or belong to another account than the email in the config file", c.tokenName)
	case status != http.StatusOK:
		return nil, statusError(status)
	}
	var answer struct {
		Issues []struct {
			Key    string `json:"key"`
			Fields struct {
				Status struct {
					Name string `json:"name"`
				} `json:"status"`
			} `json:"fields"`
		} `json:"issues"`
		Errors []any `json:"issueErrors"`
	}
	if err := json.Unmarshal(body, &answer); err != nil || answer.Issues == nil {
		return nil, errors.New("the answer of Jira has an unknown form")
	}
	statuses := map[string]string{}
	for _, issue := range answer.Issues {
		statuses[issue.Key] = issue.Fields.Status.Name
	}
	switch {
	case len(answer.Errors) > 0:
		return statuses, errors.New("not every ticket could be loaded by Jira")
	case len(statuses) == 0 && cloudIDErr != nil:
		return nil, fmt.Errorf("cannot find out the cloud ID of the site, and Jira returned no ticket without it: %w", cloudIDErr)
	}
	return statuses, nil
}

var cloudIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// cloudID asks the site for its cloud ID, without the token. It is empty when the site
// has none. The error means that the site did not say.
func (c *Client) cloudID(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, cloudIDTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.site+"/_edge/tenant_info", nil)
	if err != nil {
		return "", fmt.Errorf("make a request to Jira: %w", err)
	}
	status, body, err := c.send(req)
	switch {
	case err != nil:
		return "", err
	case status == http.StatusNotFound:
		return "", nil
	case status != http.StatusOK:
		return "", statusError(status)
	}
	var tenant struct {
		CloudID string `json:"cloudId"`
	}
	// A site without a cloud ID may answer with any page.
	if json.Unmarshal(body, &tenant) != nil || !cloudIDPattern.MatchString(tenant.CloudID) {
		return "", nil
	}
	return tenant.CloudID, nil
}

// send sends a request and reads the whole answer.
func (c *Client) send(req *http.Request) (status int, answer []byte, err error) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "porthole")
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, c.connectionError(err)
	}
	defer resp.Body.Close()
	answer, err = io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, c.connectionError(err)
	}
	return resp.StatusCode, answer, nil
}

// connectionError describes a request that got no complete answer.
func (c *Client) connectionError(err error) error {
	if e, ok := errors.AsType[*url.Error](err); ok {
		err = e.Err
	}
	if e, ok := errors.AsType[interface {
		error
		Timeout() bool
	}](err); ok && e.Timeout() {
		return errors.New("no answer from Jira in time")
	}
	// Whatever answers may repeat the request in its error.
	return fmt.Errorf("cannot reach Jira: %s", c.redact(err.Error()))
}

func statusError(status int) error {
	return fmt.Errorf("the answer of Jira is %s", strings.TrimSpace(fmt.Sprintf("%d %s", status, http.StatusText(status))))
}
