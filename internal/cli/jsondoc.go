package cli

import (
	"cmp"
	"encoding/json/v2"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/ek-hystax/porthole/internal/review"
)

// The types in this file are the documents that --json prints. Scripts read
// them, and gh-pr-tools prints the same ones. A nil slice prints as [].

// schemaVersion changes when a script that reads the document has to change. A
// new field does not count.
const schemaVersion = 1

// document is what a command prints. PR is the form that a PR has there.
type document[PR any] struct {
	SchemaVersion int       `json:"schemaVersion"`
	Command       string    `json:"command"`
	GeneratedAt   time.Time `json:"generatedAt"`
	Repo          string    `json:"repo"`
	Viewer        string    `json:"viewer"`
	PRs           []PR      `json:"prs"`
}

func newDocument[PR any](command string, report prReport, form func(review.PR) PR) document[PR] {
	d := document[PR]{
		SchemaVersion: schemaVersion,
		Command:       command,
		GeneratedAt:   report.loadedAt.UTC().Truncate(time.Second),
		Repo:          report.repo,
		Viewer:        report.viewer,
	}
	for _, pr := range report.prs {
		d.PRs = append(d.PRs, form(pr))
	}
	return d
}

type todoPRJSON struct {
	prJSON
	RequestedFromMe bool `json:"requestedFromMe"`
}

type minePRJSON struct {
	prJSON
	CI         ciJSON `json:"ci"`
	MergeState string `json:"mergeState"`
	// PendingReviewers are logins and names of teams.
	PendingReviewers []string `json:"pendingReviewers"`
	// Jira is null when the PR names no ticket.
	Jira *ticketJSON `json:"jira"`
}

type ciJSON struct {
	// State is "unknown" when the lookup failed. gh-pr-tools prints no document then.
	State      string   `json:"state"`
	FailedJobs []string `json:"failedJobs"`
}

type ticketJSON struct {
	Key string `json:"key"`
	// URL is null without a Jira site.
	URL *string `json:"url"`
	// Status is null when it is not known.
	Status *string `json:"status"`
}

// prJSON has the fields that a PR has in the document of every command.
type prJSON struct {
	Number    int          `json:"number"`
	URL       string       `json:"url"`
	Title     string       `json:"title"`
	Branch    string       `json:"branch"`
	Author    string       `json:"author"`
	IsDraft   bool         `json:"isDraft"`
	CreatedAt time.Time    `json:"createdAt"`
	UpdatedAt time.Time    `json:"updatedAt"`
	HeadOid   string       `json:"headOid"`
	Reviews   []reviewJSON `json:"reviews"`
	Approval  approvalJSON `json:"approval"`
	// Threads is null when the lookup failed for this PR.
	Threads *[]threadJSON `json:"threads"`
	// ThreadsTruncated says that GitHub has more threads than were looked at.
	ThreadsTruncated bool `json:"threadsTruncated"`
}

type reviewJSON struct {
	ID          string     `json:"id"`
	Author      string     `json:"author"`
	State       string     `json:"state"`
	SubmittedAt *time.Time `json:"submittedAt"` // null for a draft review
	CommitOid   string     `json:"commitOid"`
}

type approvalJSON struct {
	Threshold          int      `json:"threshold"`
	Approvers          []string `json:"approvers"`
	StaleApprovers     []string `json:"staleApprovers"`
	ChangesRequestedBy []string `json:"changesRequestedBy"`
	Decision           string   `json:"decision"`
}

type threadJSON struct {
	ID            string    `json:"id"`
	State         string    `json:"state"`
	Opener        string    `json:"opener"`
	LastAuthor    string    `json:"lastAuthor"`
	Watched       bool      `json:"watched"` // the profile names the opener in thread_watch_users
	CommentCount  int       `json:"commentCount"`
	Path          string    `json:"path"`
	URL           string    `json:"url"` // of the last comment
	LastCommentAt time.Time `json:"lastCommentAt"`
	Excerpt       string    `json:"excerpt"` // of the last comment
}

// newPRJSON lists the threads that listed says yes to.
func newPRJSON(pr review.PR, report prReport, listed func(review.Thread) bool) prJSON {
	approval := pr.Approval(report.threshold)
	document := prJSON{
		Number:    pr.Number,
		URL:       pr.URL,
		Title:     pr.Title,
		Branch:    pr.Branch,
		Author:    authorAsGhWritesIt(pr),
		IsDraft:   pr.Draft,
		CreatedAt: pr.CreatedAt,
		UpdatedAt: pr.UpdatedAt,
		HeadOid:   pr.Head,
		Approval: approvalJSON{
			Threshold:          approval.Threshold,
			Approvers:          approval.Approvers,
			StaleApprovers:     approval.StaleApprovers,
			ChangesRequestedBy: approval.ChangesRequestedBy,
			Decision:           string(approval.Verdict),
		},
	}
	for _, r := range pr.Reviews {
		out := reviewJSON{ID: r.ID, Author: r.Author, State: strings.ToUpper(string(r.State)), CommitOid: r.Commit}
		if !r.SubmittedAt.IsZero() {
			out.SubmittedAt = &r.SubmittedAt
		}
		document.Reviews = append(document.Reviews, out)
	}
	if pr.Threads != nil {
		document.Threads, document.ThreadsTruncated = new(newThreadsJSON(pr, report, listed)), pr.Threads.More
	}
	return document
}

// newThreadsJSON lists the threads that listed says yes to. A thread without a
// last comment has nothing to show and is left out. Its comments are deleted, or
// GitHub could not give the last one.
func newThreadsJSON(pr review.PR, report prReport, listed func(review.Thread) bool) []threadJSON {
	var list []threadJSON
	for _, t := range pr.Threads.List {
		if t.Last == nil || !listed(t) {
			continue
		}
		list = append(list, threadJSON{
			ID:            t.ID,
			State:         string(pr.ThreadState(t, report.viewer)),
			Opener:        cmp.Or(t.Opener, deletedAccount),
			LastAuthor:    cmp.Or(t.Last.Author, deletedAccount),
			Watched:       report.watched.Has(t.Opener),
			CommentCount:  t.Comments,
			Path:          t.Path,
			URL:           t.Last.URL,
			LastCommentAt: t.Last.CreatedAt,
			Excerpt:       t.Last.Excerpt(),
		})
	}
	return list
}

func newMinePRJSON(pr review.PR, report prReport) minePRJSON {
	document := minePRJSON{
		prJSON:           newPRJSON(pr, report, func(review.Thread) bool { return true }),
		CI:               ciJSON{State: unknownInDocument},
		MergeState:       mergeStateInDocument(pr.Merge),
		PendingReviewers: pendingReviewers(pr),
	}
	if pr.Checks != nil {
		ci := pr.Checks.CI()
		document.CI = ciJSON{State: string(ci.State), FailedJobs: ci.Failed}
	}
	if pr.Ticket != nil {
		document.Jira = newTicketJSON(pr.Ticket)
	}
	return document
}

func newTicketJSON(ticket *review.Ticket) *ticketJSON {
	orNull := func(text string) *string {
		if text == "" {
			return nil
		}
		return &text
	}
	return &ticketJSON{Key: ticket.Key, URL: orNull(ticket.URL), Status: orNull(ticket.Status)}
}

// unknownInDocument is the state of what is not known.
const unknownInDocument = "unknown"

// mergeStateInDocument is not Merge.State, which a table shows: a PR with a conflict is
// "dirty" here, as GitHub says, and everything that gh-pr-tools does not name is "unknown".
func mergeStateInDocument(merge *review.Merge) string {
	if merge != nil {
		switch merge.Status {
		case review.MergeBehind, review.MergeBlocked, review.MergeClean, review.MergeDirty, review.MergeUnstable, "draft", "has_hooks":
			return string(merge.Status)
		default:
		}
	}
	return unknownInDocument
}

// maxPendingReviewers is how many of them the document names.
const maxPendingReviewers = 20

func pendingReviewers(pr review.PR) []string {
	var names []string
	for _, r := range pr.Requested {
		name := cmp.Or(r.Login, r.TeamName)
		if name != "" && len(names) < maxPendingReviewers && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// deletedAccount is the login that the document has for a deleted account in a
// thread. GitHub shows the same one on its pages. In a review the login is empty,
// because gh-pr-tools gets reviews from gh, other than for the PRs that track gets by number.
const deletedAccount = "ghost"

// authorAsGhWritesIt returns the login that gh gives for the author of a PR, and
// that gh-pr-tools prints: "app/name" for an app, and "app/" for a deleted
// account. gh writes the authors of reviews without the prefix.
func authorAsGhWritesIt(pr review.PR) string {
	if pr.ByApp || pr.Author == "" {
		return "app/" + pr.Author
	}
	return pr.Author
}

// writeJSON prints a document on one line. It prints nothing when the document
// cannot be encoded.
func writeJSON(w io.Writer, document any) error {
	text, err := json.Marshal(document)
	if err != nil {
		return fmt.Errorf("encode the JSON document: %w", err)
	}
	if _, err := w.Write(append(text, '\n')); err != nil {
		return fmt.Errorf("print the JSON document: %w", err)
	}
	return nil
}
