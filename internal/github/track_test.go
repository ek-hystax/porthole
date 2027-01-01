package github_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/review"
)

// largeSet answers the lookups that ask for up to 100 PRs at a time. It fails for the request
// that has the PR broken in it.
type largeSet struct {
	broken string

	mu    sync.Mutex
	sizes map[int]int // how many requests had this many PRs
}

func (g *largeSet) RoundTrip(req *http.Request) (*http.Response, error) {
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
	g.mu.Unlock()
	var answers []string
	for _, pr := range asked {
		if pr[1] == g.broken {
			return reply(502, "")(req)
		}
		answers = append(answers, `"pr`+pr[1]+`": {"number": `+pr[2]+`, "reviewThreads": {"pageInfo": {"hasNextPage": false}, "nodes": []}}`)
	}
	return reply(200, `{"data": {"current": {"nameWithOwner": "yourorg/backend"}, "repository": {`+strings.Join(answers, ", ")+`}}}`)(req)
}

// GitHub refuses a query for several hundred PRs, and then none of them has an answer.
func TestALargeSetIsAskedForInParts(t *testing.T) {
	t.Parallel()
	for name, load := range map[string]func(*testing.T, *largeSet, []int) (found []int, failures map[int]string){
		"PRs by number": func(t *testing.T, github *largeSet, numbers []int) ([]int, map[int]string) {
			got, err := newClient(github).PRsByNumber(t.Context(), "yourorg/backend", numbers, false)
			if err != nil {
				t.Fatal(err)
			}
			var found []int
			for _, pr := range got.PRs {
				found = append(found, pr.Number)
			}
			return found, got.Failed
		},
		"threads": func(t *testing.T, github *largeSet, numbers []int) ([]int, map[int]string) {
			var prs []review.PR
			for _, number := range numbers {
				prs = append(prs, review.PR{Number: number})
			}
			failures, err := newClient(github).LoadThreads(t.Context(), "yourorg/backend", prs)
			if err != nil {
				t.Fatal(err)
			}
			var found []int
			for _, pr := range prs {
				if pr.Threads != nil {
					found = append(found, pr.Number)
				}
			}
			return found, failures
		},
	} {
		for _, tt := range []struct {
			count  int
			broken int // 0 for none
			sizes  map[int]int
		}{
			{100, 0, map[int]int{100: 1}},
			{250, 0, map[int]int{100: 2, 50: 1}},
			{250, 135, map[int]int{100: 2, 50: 1}},
		} {
			t.Run(fmt.Sprintf("%d %s, broken: %d", tt.count, name, tt.broken), func(t *testing.T) {
				t.Parallel()
				var numbers, want []int
				lost := map[int]string{}
				for i := range tt.count {
					// The order of the user is not that of the numbers.
					number := tt.count - i
					numbers = append(numbers, number)
					// PR 135 is the 116th of 250, so it is in the second request.
					if tt.broken > 0 && i >= 100 && i < 200 {
						lost[number] = "GitHub answered with 502 Bad Gateway"
					} else {
						want = append(want, number)
					}
				}
				github := &largeSet{broken: strconv.Itoa(tt.broken), sizes: map[int]int{}}
				found, failures := load(t, github, numbers)
				if diff := cmp.Diff(want, found); diff != "" {
					t.Errorf("PRs with an answer (-want +got):\n%s", diff)
				}
				if diff := cmp.Diff(lost, failures); diff != "" {
					t.Errorf("failures (-want +got):\n%s", diff)
				}
				if diff := cmp.Diff(tt.sizes, github.sizes); diff != "" {
					t.Errorf("requests by their number of PRs (-want +got):\n%s", diff)
				}
			})
		}
	}
}

// The first request has its answer, so only the context says that the rest was given up.
func TestThreadsOfALargeSetStopWithTheContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	github := &largeSet{sizes: map[int]int{}}
	client := newClient(roundTrip(func(req *http.Request) (*http.Response, error) {
		resp, err := github.RoundTrip(req)
		github.mu.Lock()
		defer github.mu.Unlock()
		if github.sizes[50] > 0 && github.sizes[100] > 0 {
			cancel()
		}
		return resp, err
	}))
	prs := make([]review.PR, 150)
	for i := range prs {
		prs[i].Number = i + 1
	}
	if _, err := client.LoadThreads(ctx, "yourorg/backend", prs); !errors.Is(err, context.Canceled) {
		t.Errorf("got the error %v, want a canceled context", err)
	}
}
