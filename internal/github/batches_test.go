package github_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/github"
	"github.com/ek-hystax/porthole/internal/review"
)

// slowGitHub answers the lookups of checks and of merge states. It fails for each
// request that has the PR broken in it.
type slowGitHub struct {
	broken string

	mu            sync.Mutex
	sizes         map[int]int // how many requests had this many PRs
	running, most int
}

var askedPR = regexp.MustCompile(`pr(\d+): pullRequest\(number: (\d+)\)`)

func (g *slowGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	var body struct {
		Query string `json:"query"`
	}
	if err := json.UnmarshalRead(req.Body, &body); err != nil {
		return nil, err
	}
	asked := askedPR.FindAllStringSubmatch(body.Query, -1)
	g.mu.Lock()
	g.sizes[len(asked)]++
	g.running++
	g.most = max(g.most, g.running)
	g.mu.Unlock()
	time.Sleep(5 * time.Millisecond) // so that requests overlap when they can
	defer func() {
		g.mu.Lock()
		g.running--
		g.mu.Unlock()
	}()
	var answers []string
	for _, pr := range asked {
		if pr[1] == g.broken {
			return reply(502, "")(req)
		}
		answers = append(answers, `"pr`+pr[1]+`": {"headRefOid": "", "changedFiles": `+pr[2]+`, "rollupCommits": {"nodes": []}}`)
	}
	return reply(200, `{"data": {"repository": {`+strings.Join(answers, ", ")+`}}}`)(req)
}

// GitHub gives up on a slow request, so a long list is asked for in parts.
func TestSlowLookupsAskForAFewPRsAtATime(t *testing.T) {
	t.Parallel()
	type lookup = func(*github.Client, context.Context, string, []review.PR) (map[int]string, error)
	for name, tt := range map[string]struct {
		load  lookup
		has   func(review.PR) bool
		sizes map[int]int
		// lost are the PRs in the request with PR 35.
		first, last int
	}{
		"checks": {
			(*github.Client).LoadChecks, func(pr review.PR) bool { return pr.Checks != nil },
			map[int]int{30: 3, 5: 1},
			31, 60,
		},
		"sizes": {
			(*github.Client).LoadSizeAndMerge, func(pr review.PR) bool { return pr.Size != nil && pr.Size.Files == pr.Number && pr.Merge != nil },
			map[int]int{10: 9, 5: 1},
			31, 40,
		},
	} {
		for _, broken := range []string{"", "35"} {
			t.Run(fmt.Sprintf("%s, broken: %q", name, broken), func(t *testing.T) {
				t.Parallel()
				var prs []review.PR
				for number := 1; number <= 95; number++ {
					prs = append(prs, review.PR{Number: number})
				}
				fake := &slowGitHub{broken: broken, sizes: map[int]int{}}
				failures, err := tt.load(newClient(fake), t.Context(), "yourorg/backend", prs)
				if err != nil {
					t.Fatal(err)
				}
				want := map[int]string{}
				for _, pr := range prs {
					lost := broken != "" && pr.Number >= tt.first && pr.Number <= tt.last
					if lost {
						want[pr.Number] = "GitHub answered with 502 Bad Gateway"
					}
					if tt.has(pr) == lost {
						t.Errorf("#%d has an answer: %v, want %v", pr.Number, !lost, lost)
					}
				}
				if diff := cmp.Diff(want, failures); diff != "" {
					t.Errorf("failures (-want +got):\n%s", diff)
				}
				if diff := cmp.Diff(tt.sizes, fake.sizes); diff != "" {
					t.Errorf("requests by their number of PRs (-want +got):\n%s", diff)
				}
				if fake.most < 2 || fake.most > 3 {
					t.Errorf("%d requests ran at the same time, want 2 or 3", fake.most)
				}
			})
		}
	}
}

func TestSlowLookupsFailWhenEveryRequestDoes(t *testing.T) {
	t.Parallel()
	prs := make([]review.PR, 25)
	for i := range prs {
		prs[i].Number = i + 1
	}
	failures, err := newClient(reply(502, "")).LoadSizeAndMerge(t.Context(), "yourorg/backend", prs)
	if err == nil || failures != nil {
		t.Errorf("got the failures %v and the error %v, want only an error", failures, err)
	}
}
