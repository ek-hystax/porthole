package review_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/ek-hystax/porthole/internal/review"
)

// run is a check run of the workflow CI that has ended. It started at this minute.
func run(name string, minute int, conclusion string) review.Check {
	return review.Check{
		Workflow: "CI", Name: name, StartedAt: time.Date(2026, 12, 1, 9, minute, 0, 0, time.UTC),
		Status: "completed", Conclusion: conclusion,
	}
}

func TestCI(t *testing.T) {
	t.Parallel()
	queued := review.Check{Workflow: "CI", Name: "test", Status: "queued"}
	started := run("test", 5, "")
	started.Status = "in_progress"
	otherWorkflow := run("test", 5, "success")
	otherWorkflow.Workflow = "Nightly"
	tests := map[string]struct {
		checks []review.Check
		want   review.CI
	}{
		"no checks":                       {nil, review.CI{State: review.CINone}},
		"passed":                          {[]review.Check{run("test", 0, "success"), run("lint", 0, "skipped")}, review.CI{State: review.CIPass}},
		"failed":                          {[]review.Check{run("test", 0, "failure"), run("lint", 0, "success")}, review.CI{State: review.CIFail, Failed: []string{"CI / test"}}},
		"passed on a re-run":              {[]review.Check{run("test", 0, "failure"), run("test", 5, "success")}, review.CI{State: review.CIPass}},
		"the re-run is listed first":      {[]review.Check{run("test", 5, "success"), run("test", 0, "failure")}, review.CI{State: review.CIPass}},
		"failed on a re-run":              {[]review.Check{run("test", 0, "success"), run("test", 5, "failure")}, review.CI{State: review.CIFail, Failed: []string{"CI / test"}}},
		"the re-run is going":             {[]review.Check{run("test", 0, "failure"), started}, review.CI{State: review.CIPending}},
		"the re-run has not started":      {[]review.Check{queued, run("test", 5, "failure")}, review.CI{State: review.CIPending}},
		"a failure beside a pending one":  {[]review.Check{started, run("lint", 0, "failure")}, review.CI{State: review.CIFail, Failed: []string{"CI / lint"}}},
		"a pending one beside a failure":  {[]review.Check{run("lint", 0, "failure"), started}, review.CI{State: review.CIFail, Failed: []string{"CI / lint"}}},
		"the same job of two workflows":   {[]review.Check{run("test", 0, "failure"), otherWorkflow}, review.CI{State: review.CIFail, Failed: []string{"CI / test"}}},
		"a commit status is pending":      {[]review.Check{{Name: "deploy", State: "pending"}}, review.CI{State: review.CIPending}},
		"a commit status failed":          {[]review.Check{{Name: "deploy", State: "error"}}, review.CI{State: review.CIFail, Failed: []string{"deploy"}}},
		"a commit status passed":          {[]review.Check{{Name: "deploy", State: "success"}}, review.CI{State: review.CIPass}},
		"a failed check that has no name": {[]review.Check{{State: "failure"}}, review.CI{State: review.CIFail}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if diff := cmp.Diff(tt.want, review.Checks{List: tt.checks}.CI(), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("CI (-want +got):\n%s", diff)
			}
		})
	}
}

// This looks like a bug of gh-pr-tools and is kept: neither run is the latest,
// so the cancelled one counts beside the one that passed.
func TestTwoRunsWithTheSameStartTimeBothCount(t *testing.T) {
	t.Parallel()
	checks := review.Checks{List: []review.Check{run("test", 0, "cancelled"), run("test", 0, "success")}}
	want := review.CI{State: review.CIFail, Failed: []string{"CI / test"}}
	if diff := cmp.Diff(want, checks.CI()); diff != "" {
		t.Errorf("CI (-want +got):\n%s", diff)
	}
}

func TestFailedChecksAreNamedOnceAndUpTo20(t *testing.T) {
	t.Parallel()
	var checks review.Checks
	var want []string
	for i := range 25 {
		// Two runs with one start time both count, and have one name.
		name := fmt.Sprintf("test %d", 25-i)
		checks.List = append(checks.List, run(name, 0, "failure"), run(name, 0, "cancelled"))
		if i < 20 {
			want = append(want, "CI / "+name)
		}
	}
	if diff := cmp.Diff(want, checks.CI().Failed); diff != "" {
		t.Errorf("failed checks (-want +got):\n%s", diff)
	}
}
