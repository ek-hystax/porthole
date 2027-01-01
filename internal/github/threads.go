package github

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/ek-hystax/porthole/internal/review"
)

// The sizes are those of gh-pr-tools. GitHub prices a query by the page sizes it
// asks for, and every thread brings two lists of comments. Most PRs have few
// threads, so the first page of them is small.
const (
	firstThreads = 25
	pageSize     = 100
	// maxPages is how many pages are read of the threads and of the files of a PR.
	// That is 925 threads or 1000 files.
	maxPages = 10
	// maxPagesPerRequest is a limit for the requests after the first pages.
	maxPagesPerRequest = 50
)

const (
	// The whole threads are for the JSON document.
	threadsFragment = `
fragment threads on PullRequestReviewThreadConnection {
  pageInfo { hasNextPage endCursor }
  nodes {
    id
    path
    isResolved
    comments(first: 1) { totalCount nodes { author { login } } }
    lastComments: comments(last: 1) { nodes { author { login } url createdAt bodyText } }
  }
}`
	// A table only counts the threads.
	threadStatesFragment = `
fragment threads on PullRequestReviewThreadConnection {
  pageInfo { hasNextPage endCursor }
  nodes {
    isResolved
    comments(first: 1) { totalCount nodes { author { login } } }
    lastComments: comments(last: 1) { nodes { author { login } } }
  }
}`
	filesFragment = `
fragment files on PullRequestChangedFileConnection {
  pageInfo { hasNextPage endCursor }
  nodes { viewerViewedState }
}`
)

// LoadThreads looks up the review threads of PRs that are all in one repo, and
// stores them in the PRs. When the lookup fails for one PR, its Threads stay nil.
// When only a later page fails, the PR gets the threads before it and is marked
// as having more. Threads from an earlier lookup are dropped in any case.
//
// The first result has the number of each PR whose lookup failed, on the first
// page or a later one, with the reason. The reason is "" when GitHub gave none. A PR
// is there too when GitHub reports an error beside its threads, because one of them
// may be wrong or missing.
// The error means that no PR got any threads, or that ctx is done.
func (c *Client) LoadThreads(ctx context.Context, repo string, prs []review.PR) (map[int]string, error) {
	threads, _, err := c.loadDetails(ctx, repo, prs, false)
	return threads, err
}

// LoadThreadsAndFiles is LoadThreads for a table. The threads have only what is needed
// to count them, without their texts and links. It also looks up how many files of the
// PRs the user has viewed. As in gh-pr-tools, a PR without threads because of a
// failure gets no Files either. The first two results are the failures of the
// threads and those of the files, each as in LoadThreads.
func (c *Client) LoadThreadsAndFiles(ctx context.Context, repo string, prs []review.PR) (threads, files map[int]string, err error) {
	return c.loadDetails(ctx, repo, prs, true)
}

func (c *Client) loadDetails(ctx context.Context, repo string, prs []review.PR, forTable bool) (threads, files map[int]string, err error) {
	if len(prs) == 0 {
		return nil, nil, nil
	}
	// The PRs can come from an earlier lookup. What is not found now is not known.
	for i := range prs {
		prs[i].Threads = nil
		if forTable {
			prs[i].Files = nil
		}
	}
	all, err := c.firstPages(ctx, repo, prs, forTable)
	if err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil { // only some of the requests may have failed
		return nil, nil, fmt.Errorf("look up the review threads: %w", err)
	}
	for {
		plan := planPages(all)
		if len(plan) == 0 {
			break
		}
		// An entry leaves the plan when it fails, so this ends.
		c.nextPages(ctx, repo, plan, forTable)
		if err := ctx.Err(); err != nil {
			return nil, nil, fmt.Errorf("look up the review threads: %w", err)
		}
	}
	threads, files = map[int]string{}, map[int]string{}
	for i, d := range all {
		if d.threads.failed || d.threads.faulty {
			threads[d.number] = d.threads.failure
		}
		if forTable && (d.files.failed || d.files.faulty) {
			files[d.number] = d.files.failure
		}
		if d.threads.firstPageFailed() {
			if forTable {
				files[d.number] = d.threads.failure
			}
			continue
		}
		prs[i].Threads = d.toThreads()
		if forTable && !d.files.firstPageFailed() {
			prs[i].Files = d.toFiles()
		}
	}
	return threads, files, nil
}

// details is what is known so far about one PR.
type details struct {
	number       int
	threads      pages[threadNode]
	files        pages[fileNode]
	changedFiles int
	// fileOffsets says that the cursors of the files are offsets, so that any page
	// can be asked for before the ones ahead of it are there.
	fileOffsets bool
}

// connection is one page of a list, as GitHub sends it.
type connection[T any] struct {
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []T `json:"nodes"` // null when GitHub could not give the page
}

// pages is a list that comes page by page.
type pages[T any] struct {
	nodes  []T
	count  int // the pages in nodes
	more   bool
	cursor string // where the next page starts
	failed bool
	// faulty says that GitHub reported an error about a part of a page.
	faulty bool
	// failure is why the list is failed or faulty, if GitHub gave a reason.
	failure string
}

// add adds the next page. faulty says that there was an error about it, and reason why.
func (p *pages[T]) add(page connection[T], reason string, faulty bool) {
	if faulty || page.Nodes == nil {
		p.faulty, p.failure = true, reason
	}
	if page.Nodes == nil {
		p.failed = true
		return
	}
	p.nodes = append(p.nodes, page.Nodes...)
	p.count++
	p.more, p.cursor = page.PageInfo.HasNextPage, page.PageInfo.EndCursor
}

func (p *pages[T]) wantsMore() bool       { return p.more && !p.failed && p.count < maxPages }
func (p *pages[T]) firstPageFailed() bool { return p.failed && p.count == 0 }
func (p *pages[T]) incomplete() bool      { return p.more || p.failed }

// prPages is the answer for one PR. A PR that GitHub did not find is null, which
// leaves every field empty.
type prPages struct {
	ReviewThreads connection[threadNode] `json:"reviewThreads"`
	ChangedFiles  int                    `json:"changedFiles"`
	Files         connection[fileNode]   `json:"files"`
}

type threadNode struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	IsResolved bool   `json:"isResolved"`
	Comments   struct {
		TotalCount int           `json:"totalCount"`
		Nodes      []commentNode `json:"nodes"`
	} `json:"comments"`
	LastComments struct {
		// An entry is null when GitHub could not give the comment.
		Nodes []*commentNode `json:"nodes"`
	} `json:"lastComments"`
}

type commentNode struct {
	Author    actor     `json:"author"` // null for a deleted account
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"createdAt"`
	BodyText  string    `json:"bodyText"`
}

type fileNode struct {
	ViewerViewedState string `json:"viewerViewedState"`
}

// firstPages asks for the first page of every PR, in one request for each 100 PRs. Its
// result has one entry for each PR, in the same order. The error means that every request has
// failed.
func (c *Client) firstPages(ctx context.Context, repo string, prs []review.PR, forTable bool) ([]*details, error) {
	selection, fragments := fmt.Sprintf("reviewThreads(first: %d) { ...threads }", firstThreads), threadsFragment
	if forTable {
		selection += fmt.Sprintf(" changedFiles files(first: %d) { ...files }", pageSize)
		fragments = threadStatesFragment + filesFragment
	}
	all, byNumber := make([]*details, len(prs)), make(map[int]*details, len(prs))
	for i, pr := range prs {
		all[i] = &details{number: pr.Number}
		byNumber[pr.Number] = all[i]
	}
	failures, err := inBatches(prs, prsPerRequest, func(batch []review.PR) (map[int]string, error) {
		answer, partial, err := eachPR[prPages](ctx, c, "ReviewThreads", repo, batch, selection, fragments)
		if err != nil {
			return nil, err
		}
		for _, pr := range batch {
			alias := fmt.Sprintf("pr%d", pr.Number)
			first, d := answer[alias], byNumber[pr.Number]
			d.changedFiles = first.ChangedFiles
			reason, faulty := partial.about(alias, "reviewThreads")
			d.threads.add(first.ReviewThreads, reason, faulty)
			if forTable {
				reason, faulty := partial.about(alias, "files")
				d.files.add(first.Files, reason, faulty)
				d.fileOffsets = d.files.cursor == offsetCursor(1)
			}
		}
		return nil, nil // the details have the failures
	})
	// These are the PRs of a request that failed as a whole.
	for number, reason := range failures {
		byNumber[number].threads.add(connection[threadNode]{}, reason, true)
		byNumber[number].files.add(connection[fileNode]{}, reason, true)
	}
	return all, err
}

// offsetCursor is the cursor after a number of full pages of files. GitHub does
// not document that these cursors are the encoded number of files, so this is
// only used for a PR whose first page ended with exactly this cursor. The cursors
// of threads have no such form.
func offsetCursor(pages int) string {
	return base64.RawStdEncoding.EncodeToString([]byte(strconv.Itoa(pages * pageSize)))
}

// pageEntry is one page to ask for.
type pageEntry struct {
	alias string // its name in the query
	of    *details
	files bool // a page of files and not of threads
	after string
}

// planPages lists the pages for the next request. Each PR gets one page of
// threads, because the next cursor is not known before. Of the files it gets
// every page that is left, when their cursors are offsets.
//
// Threads go first, so that pages of files never push them into a later request.
// What does not fit waits for the next one.
func planPages(all []*details) []pageEntry {
	var threads, files []pageEntry
	for _, d := range all {
		if d.threads.firstPageFailed() {
			continue
		}
		if d.threads.wantsMore() {
			threads = append(threads, pageEntry{alias: fmt.Sprintf("t%d", d.number), of: d, after: d.threads.cursor})
		}
		if !d.files.wantsMore() {
			continue
		}
		if !d.fileOffsets {
			files = append(files, pageEntry{alias: fmt.Sprintf("f%d", d.number), of: d, files: true, after: d.files.cursor})
			continue
		}
		// GitHub says that there is a next page, whatever the number of files says.
		last := min(max((d.changedFiles+pageSize-1)/pageSize, d.files.count+1), maxPages)
		for page := d.files.count; page < last; page++ {
			files = append(files, pageEntry{alias: fmt.Sprintf("f%d_%d", d.number, page), of: d, files: true, after: offsetCursor(page)})
		}
	}
	plan := append(threads, files...)
	return plan[:min(len(plan), maxPagesPerRequest)]
}

// nextPages asks for the planned pages in one request and adds them. When the
// request fails, so does each of its pages.
func (c *Client) nextPages(ctx context.Context, repo string, plan []pageEntry, forTable bool) {
	var parameters, fields strings.Builder
	variables := map[string]any{}
	hasThreads, hasFiles := false, false
	for i, entry := range plan {
		cursor := fmt.Sprintf("c%d", i)
		variables[cursor] = entry.after
		fmt.Fprintf(&parameters, ", $%s: String!", cursor)
		list, fragment := "reviewThreads", "threads"
		if entry.files {
			list, fragment = "files", "files"
			hasFiles = true
		} else {
			hasThreads = true
		}
		fmt.Fprintf(&fields, "    %s: pullRequest(number: %d) { %s(first: %d, after: $%s) { ...%s } }\n",
			entry.alias, entry.of.number, list, pageSize, cursor, fragment)
	}
	query := "query MoreReviewThreads($owner: String!, $name: String!" + parameters.String() + ") {\n  repository(owner: $owner, name: $name) {\n" + fields.String() + "  }\n}"
	// A fragment that is not used is an error.
	switch {
	case hasThreads && forTable:
		query += threadStatesFragment
	case hasThreads:
		query += threadsFragment
	}
	if hasFiles {
		query += filesFragment
	}
	answer, partial, err := pullRequests[prPages](ctx, c, query, repo, variables)
	if err != nil {
		answer = nil // every page below is empty then, and so has failed
	}
	for _, entry := range plan {
		page := answer[entry.alias]
		reason, faulty := partial.about(entry.alias)
		if err != nil {
			reason = err.Error()
		}
		if entry.files {
			entry.of.files.add(page.Files, reason, faulty)
		} else {
			entry.of.threads.add(page.ReviewThreads, reason, faulty)
		}
	}
}

// eachPR asks for the same fields of every PR in one request. The name is that of
// the query. The answers have the names "pr1" for PR 1 and so on. The error means
// that there is no answer for any PR.
func eachPR[T any](ctx context.Context, c *Client, name, repo string, prs []review.PR, selection, fragments string) (map[string]T, QueryErrors, error) {
	var query strings.Builder
	query.WriteString("query " + name + "($owner: String!, $name: String!) {\n  repository(owner: $owner, name: $name) {\n")
	for _, pr := range prs {
		fmt.Fprintf(&query, "    pr%d: pullRequest(number: %[1]d) { %s }\n", pr.Number, selection)
	}
	query.WriteString("  }\n}" + fragments)
	answer, partial, err := pullRequests[T](ctx, c, query.String(), repo, nil)
	if err != nil {
		return nil, nil, err
	}
	if answer == nil {
		return nil, nil, fmt.Errorf("GitHub did not return the repo %s: %w", repo, partial)
	}
	return answer, partial, nil
}

// pullRequests sends a query that has one field for each page or PR, and returns
// the answers by the names of the fields.
func pullRequests[T any](ctx context.Context, c *Client, query, repo string, variables map[string]any) (map[string]T, QueryErrors, error) {
	owner, name, _ := strings.Cut(repo, "/")
	all := map[string]any{"owner": owner, "name": name}
	maps.Copy(all, variables)
	var data struct {
		Repository map[string]T `json:"repository"`
	}
	partial, err := c.GraphQL(ctx, query, all, &data)
	return data.Repository, partial, err
}

func (d *details) toThreads() *review.Threads {
	threads := &review.Threads{More: d.threads.incomplete()}
	for _, node := range d.threads.nodes {
		thread := review.Thread{ID: node.ID, Path: node.Path, Resolved: node.IsResolved, Comments: node.Comments.TotalCount}
		if first := node.Comments.Nodes; len(first) > 0 {
			thread.Opener = first[0].Author.Login
		}
		if last := node.LastComments.Nodes; len(last) > 0 && last[0] != nil {
			thread.Last = &review.Comment{Author: last[0].Author.Login, URL: last[0].URL, CreatedAt: last[0].CreatedAt, Text: last[0].BodyText}
		}
		threads.List = append(threads.List, thread)
	}
	return threads
}

func (d *details) toFiles() *review.Files {
	files := &review.Files{Listed: len(d.files.nodes), Changed: d.changedFiles, More: d.files.incomplete()}
	for _, node := range d.files.nodes {
		if node.ViewerViewedState == "VIEWED" {
			files.Viewed++
		}
	}
	return files
}
