package cli

import (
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
	// Threads is null when the threads are not known. Porthole does not look them
	// up yet.
	Threads          *struct{} `json:"threads"`
	ThreadsTruncated bool      `json:"threadsTruncated"`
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

func newPRJSON(pr review.PR, threshold int) prJSON {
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
	return document
}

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
