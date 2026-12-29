package review_test

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/review"
)

// legacyResult is what the rules of gh-pr-tools say about one PR.
type legacyResult struct {
	Name               string         `json:"name"`
	Approvers          []string       `json:"approvers"`
	StaleApprovers     []string       `json:"staleApprovers"`
	ChangesRequestedBy []string       `json:"changesRequestedBy"`
	Verdict            review.Verdict `json:"verdict"`
	IsReviewer         bool           `json:"isReviewer"`
	Requested          bool           `json:"requested"`
	WaitingSince       time.Time      `json:"waitingSince"`
}

// TestTheRulesMatchGhPrTools compares the rules with saved results of the old
// ones. testdata/legacy/SOURCE says where those come from.
func TestTheRulesMatchGhPrTools(t *testing.T) {
	t.Parallel()
	type account struct {
		Login string `json:"login"`
	}
	var cases []struct {
		Name      string `json:"name"`
		Me        string `json:"me"`
		Threshold int    `json:"threshold"`
		PR        struct {
			Author         account   `json:"author"`
			HeadRefOid     string    `json:"headRefOid"`
			CreatedAt      time.Time `json:"createdAt"`
			UpdatedAt      time.Time `json:"updatedAt"`
			ReviewRequests []account `json:"reviewRequests"`
			Reviews        []struct {
				Author      account   `json:"author"`
				State       string    `json:"state"`
				SubmittedAt time.Time `json:"submittedAt"` // null stays zero
				Commit      struct {
					Oid string `json:"oid"`
				} `json:"commit"`
			} `json:"reviews"`
		} `json:"pr"`
	}
	readLegacy(t, "approval.cases.json", &cases)
	var want []legacyResult
	readLegacy(t, "approval.want.json", &want)
	if len(cases) == 0 || len(cases) != len(want) {
		t.Fatalf("got %d cases and %d results, want the same number and at least one", len(cases), len(want))
	}
	for i, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			// gh writes the prefix, and review.PR has a field for it.
			author, byApp := strings.CutPrefix(c.PR.Author.Login, "app/")
			pr := review.PR{
				Author:    author,
				ByApp:     byApp,
				Head:      c.PR.HeadRefOid,
				CreatedAt: c.PR.CreatedAt,
				UpdatedAt: c.PR.UpdatedAt,
			}
			for _, r := range c.PR.ReviewRequests {
				pr.Requested = append(pr.Requested, review.Reviewer{Login: r.Login})
			}
			for _, r := range c.PR.Reviews {
				pr.Reviews = append(pr.Reviews, review.Review{
					Author:      r.Author.Login,
					State:       review.State(strings.ToLower(r.State)),
					SubmittedAt: r.SubmittedAt,
					Commit:      r.Commit.Oid,
				})
			}
			approval := pr.Approval(c.Threshold)
			got := legacyResult{
				Name:               c.Name,
				Approvers:          approval.Approvers,
				StaleApprovers:     approval.StaleApprovers,
				ChangesRequestedBy: approval.ChangesRequestedBy,
				Verdict:            approval.Verdict,
				IsReviewer:         pr.IsReviewer(c.Me),
				Requested:          pr.IsRequested(c.Me),
				WaitingSince:       pr.WaitingSince(c.Me),
			}
			if diff := cmp.Diff(want[i], got, emptyIsNil); diff != "" {
				t.Errorf("mismatch (-gh-pr-tools +porthole):\n%s", diff)
			}
		})
	}
}

// emptyIsNil compares lists by what they hold.
var emptyIsNil = cmp.Transformer("list", func(list []string) string { return strings.Join(list, ",") })

func readLegacy(t *testing.T, name string, into any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "legacy", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}
