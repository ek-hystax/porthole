package cli

import (
	"cmp"
	"encoding/json/v2"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ek-hystax/porthole/internal/review"
)

// The types in this file are the documents that --json prints. Scripts read
// them, and gh-pr-tools prints the same ones. A nil slice prints as [].

// schemaVersion changes when a script that reads the document has to change. A
// new field does not count.
const schemaVersion = 1

type todoDocument struct {
	SchemaVersion int          `json:"schemaVersion"`
	Command       string       `json:"command"`
	GeneratedAt   time.Time    `json:"generatedAt"`
	Repo          string       `json:"repo"`
	Viewer        string       `json:"viewer"`
	PRs           []todoPRJSON `json:"prs"`
}

type todoPRJSON struct {
	prJSON
	RequestedFromMe bool `json:"requestedFromMe"`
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

func newPRJSON(pr review.PR, threshold int, viewer string, watched review.WatchList) prJSON {
	approval := pr.Approval(threshold)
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
		document.Threads, document.ThreadsTruncated = new(newThreadsJSON(pr, viewer, watched)), pr.Threads.More
	}
	return document
}

// newThreadsJSON lists the threads that the viewer opened. A thread without a
// last comment has nothing to show and is left out. Its comments are deleted, or
// GitHub could not give the last one.
func newThreadsJSON(pr review.PR, viewer string, watched review.WatchList) []threadJSON {
	var list []threadJSON
	for _, t := range pr.Threads.List {
		if t.Last == nil || !t.OpenedBy(viewer) {
			continue
		}
		list = append(list, threadJSON{
			ID:            t.ID,
			State:         string(pr.ThreadState(t, viewer)),
			Opener:        t.Opener,
			LastAuthor:    cmp.Or(t.Last.Author, deletedAccount),
			Watched:       watched.Has(t.Opener),
			CommentCount:  t.Comments,
			Path:          t.Path,
			URL:           t.Last.URL,
			LastCommentAt: t.Last.CreatedAt,
			Excerpt:       t.Last.Excerpt(),
		})
	}
	return list
}

// deletedAccount is the login that the document has for a deleted account in a
// thread. GitHub shows the same one on its pages. In a review the login is empty,
// because gh-pr-tools gets reviews from gh.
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
