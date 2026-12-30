package review_test

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/ek-hystax/porthole/internal/review"
)

// legacyResult is what the rules of gh-pr-tools say about one PR.
type legacyResult struct {
	Name               string         `json:"name"`
	Approvers          []string       `json:"approvers"`
	StaleApprovers     []string       `json:"staleApprovers"`
	ChangesRequestedBy []string       `json:"changesRequestedBy"`
	Verdict            review.Verdict `json:"verdict"`
	TeamApprovers      []string       `json:"teamApprovers"`
	StaleTeamApprovers []string       `json:"staleTeamApprovers"`
	IsReviewer         bool           `json:"isReviewer"`
	Requested          bool           `json:"requested"`
	WaitingSince       time.Time      `json:"waitingSince"`
	// Mine is the last review of the user as the table shows it, or "-".
	Mine        string `json:"mine"`
	NewChanges  bool   `json:"newChanges"`
	NeedsAction bool   `json:"needsAction"`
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
		// Teams has the members of the teams of the organization, by name.
		Teams map[string][]string `json:"teams"`
		PR    struct {
			Author         account   `json:"author"`
			HeadRefOid     string    `json:"headRefOid"`
			CreatedAt      time.Time `json:"createdAt"`
			UpdatedAt      time.Time `json:"updatedAt"`
			ReviewRequests []struct {
				account
				Slug string `json:"slug"` // of a team, with the organization
			} `json:"reviewRequests"`
			Reviews []struct {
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
				pr.Requested = append(pr.Requested, review.Reviewer{Login: r.Login, Team: r.Slug})
			}
			for _, r := range c.PR.Reviews {
				pr.Reviews = append(pr.Reviews, review.Review{
					Author:      r.Author.Login,
					State:       review.State(strings.ToLower(r.State)),
					SubmittedAt: r.SubmittedAt,
					Commit:      r.Commit.Oid,
				})
			}
			teams := &review.Teams{}
			for name, members := range c.Teams {
				if slices.Contains(members, c.Me) {
					teams.List = append(teams.List, review.Team{Name: "yourorg/" + name, Members: members})
				}
			}
			approval := pr.Approval(c.Threshold)
			byTeams := approval.ByTeams(teams)
			got := legacyResult{
				Name:               c.Name,
				Approvers:          approval.Approvers,
				StaleApprovers:     approval.StaleApprovers,
				ChangesRequestedBy: approval.ChangesRequestedBy,
				Verdict:            approval.Verdict,
				TeamApprovers:      byTeams.Approvers,
				StaleTeamApprovers: byTeams.StaleApprovers,
				IsReviewer:         pr.IsReviewer(c.Me, teams),
				Requested:          pr.IsRequested(c.Me, teams),
				WaitingSince:       pr.WaitingSince(c.Me),
				Mine:               strings.ReplaceAll(string(pr.ReviewState(c.Me)), "_", " "),
				NewChanges:         pr.HasNewChanges(c.Me),
				NeedsAction:        pr.NeedsAction(c.Me),
			}
			if got.Mine == "" {
				got.Mine = "-"
			}
			if diff := cmp.Diff(want[i], got, emptyIsNil); diff != "" {
				t.Errorf("mismatch (-gh-pr-tools +porthole):\n%s", diff)
			}
		})
	}
}

// legacyCount is how many threads of a kind there are, in each state.
type legacyCount struct {
	Total    int `json:"total"`
	Pending  int `json:"pending"`
	Answered int `json:"answered"`
	Resolved int `json:"resolved"`
}

func newLegacyCount(c review.ThreadCount) legacyCount {
	return legacyCount{c.Total(), c.Pending, c.Answered, c.Resolved}
}

type legacyWatched struct {
	Login string `json:"login"`
	legacyCount
}

type legacyThread struct {
	State   review.ThreadState `json:"state"`
	Watched bool               `json:"watched"`
	Excerpt string             `json:"excerpt"`
}

// legacyThreads is what the rules of gh-pr-tools say about the threads of a PR.
type legacyThreads struct {
	Name      string          `json:"name"`
	Threads   []legacyThread  `json:"threads"`
	Mine      legacyCount     `json:"mine"`
	Unwatched legacyCount     `json:"unwatched"`
	Watched   []legacyWatched `json:"watched"`
}

func TestTheThreadRulesMatchGhPrTools(t *testing.T) {
	t.Parallel()
	type account struct {
		Login string `json:"login"`
	}
	type comments struct {
		TotalCount int `json:"totalCount"`
		Nodes      []struct {
			Author   account `json:"author"` // null stays empty
			BodyText string  `json:"bodyText"`
		} `json:"nodes"`
	}
	var cases []struct {
		Name  string `json:"name"`
		Me    string `json:"me"`
		Watch string `json:"watch"` // separated by commas
		PR    struct {
			Author    account   `json:"author"`
			Assignees []account `json:"assignees"`
		} `json:"pr"`
		Threads []struct {
			IsResolved   bool     `json:"isResolved"`
			Comments     comments `json:"comments"`
			LastComments comments `json:"lastComments"`
		} `json:"threads"`
	}
	readLegacy(t, "threads.cases.json", &cases)
	var want []legacyThreads
	readLegacy(t, "threads.want.json", &want)
	if len(cases) == 0 || len(cases) != len(want) {
		t.Fatalf("got %d cases and %d results, want the same number and at least one", len(cases), len(want))
	}
	for i, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			author, byApp := strings.CutPrefix(c.PR.Author.Login, "app/")
			pr := review.PR{Author: author, ByApp: byApp, Threads: &review.Threads{}}
			for _, a := range c.PR.Assignees {
				pr.Assignees = append(pr.Assignees, a.Login)
			}
			// The config file has a list and no spaces around a login.
			var logins []string
			for login := range strings.SplitSeq(c.Watch, ",") {
				if login = strings.TrimSpace(login); login != "" {
					logins = append(logins, login)
				}
			}
			watched := review.NewWatchList(logins)
			got := legacyThreads{Name: c.Name}
			for _, from := range c.Threads {
				thread := review.Thread{Resolved: from.IsResolved, Comments: from.Comments.TotalCount}
				if len(from.Comments.Nodes) > 0 {
					thread.Opener = from.Comments.Nodes[0].Author.Login
				}
				var excerpt string
				if len(from.LastComments.Nodes) > 0 {
					last := from.LastComments.Nodes[0]
					thread.Last = &review.Comment{Author: last.Author.Login, Text: last.BodyText}
					excerpt = thread.Last.Excerpt()
				}
				pr.Threads.List = append(pr.Threads.List, thread)
				got.Threads = append(got.Threads, legacyThread{pr.ThreadState(thread, c.Me), watched.Has(thread.Opener), excerpt})
			}
			counts := pr.CountThreads(c.Me, watched)
			got.Mine, got.Unwatched = newLegacyCount(counts.Mine), newLegacyCount(counts.General)
			for i, count := range counts.Watched {
				got.Watched = append(got.Watched, legacyWatched{watched[i], newLegacyCount(count)})
			}
			if diff := cmp.Diff(want[i], got, cmpopts.EquateEmpty(), cmp.AllowUnexported(legacyWatched{})); diff != "" {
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

// legacyCI is what the rules of gh-pr-tools say about the checks of a PR.
type legacyCI struct {
	Name       string         `json:"name"`
	State      review.CIState `json:"state"`
	FailedJobs []string       `json:"failedJobs"`
}

func TestTheCIRulesMatchGhPrTools(t *testing.T) {
	t.Parallel()
	var cases []struct {
		Name   string `json:"name"`
		Checks []struct {
			WorkflowName string    `json:"workflowName"`
			Name         string    `json:"name"`
			Status       string    `json:"status"`
			Conclusion   string    `json:"conclusion"` // null stays empty
			StartedAt    time.Time `json:"startedAt"`  // null stays zero
			// A commit status has these three.
			Context   string    `json:"context"`
			State     string    `json:"state"`
			CreatedAt time.Time `json:"createdAt"`
		} `json:"statusCheckRollup"`
	}
	readLegacy(t, "checks.cases.json", &cases)
	var want []legacyCI
	readLegacy(t, "checks.want.json", &want)
	if len(cases) == 0 || len(cases) != len(want) {
		t.Fatalf("got %d cases and %d results, want the same number and at least one", len(cases), len(want))
	}
	for i, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			var checks review.Checks
			for _, from := range c.Checks {
				check := review.Check{
					Workflow:   from.WorkflowName,
					Name:       from.Name,
					StartedAt:  from.StartedAt,
					Status:     strings.ToLower(from.Status),
					Conclusion: strings.ToLower(from.Conclusion),
				}
				if from.State != "" {
					check = review.Check{Name: from.Context, StartedAt: from.CreatedAt, State: strings.ToLower(from.State)}
				}
				checks.List = append(checks.List, check)
			}
			ci := checks.CI()
			got := legacyCI{Name: c.Name, State: ci.State, FailedJobs: ci.Failed}
			if diff := cmp.Diff(want[i], got, emptyIsNil); diff != "" {
				t.Errorf("mismatch (-gh-pr-tools +porthole):\n%s", diff)
			}
		})
	}
}
