package review

import (
	"slices"
	"time"
)

// Checks are the CI checks of the newest commit of a PR.
type Checks struct {
	List []Check // in the order the code host lists them
	More bool    // the commit has more checks than are in List
}

// Check is one run of a CI job, or a commit status, which a service outside the
// code host sets. The texts of the code host are in lower case.
type Check struct {
	Workflow string // empty for a commit status, and for a run that no workflow started
	Name     string
	// StartedAt is when the run started or the commit status was set. It is zero
	// when the run has not started.
	StartedAt time.Time

	Status     string // how far a run is, such as "queued" or "completed"
	Conclusion string // how a run ended, such as "success". Empty until then
	State      string // what a commit status says, such as "success"
}

func (c Check) failed() bool {
	switch c.Conclusion {
	case "failure", "cancelled", "timed_out", "action_required", "startup_failure", "stale":
		return true
	}
	return c.State == "error" || c.State == "failure"
}

func (c Check) pending() bool {
	switch c.Status {
	case "in_progress", "queued", "pending", "requested", "waiting":
		return true
	case "completed":
		return c.Conclusion == ""
	}
	return c.State == "pending" || c.State == "expected"
}

// title is the name of the check with its workflow, as gh-pr-tools writes it.
func (c Check) title() string {
	if c.Workflow == "" {
		return c.Name
	}
	return c.Workflow + " / " + c.Name
}

// startsAfter says whether the check started later than another one. A run that
// has not started is later than any that has.
func (c Check) startsAfter(other Check) bool {
	if c.StartedAt.IsZero() || other.StartedAt.IsZero() {
		return c.StartedAt.IsZero() && !other.StartedAt.IsZero()
	}
	return c.StartedAt.After(other.StartedAt)
}

// CIState is what the checks of a PR say together.
type CIState string

// The states of CI.
const (
	CIPass    CIState = "pass"
	CIFail    CIState = "fail"    // a check failed, and others may still run
	CIPending CIState = "pending" // none failed so far
	CINone    CIState = "none"    // there are no checks
)

// maxFailed is how many failed checks are named.
const maxFailed = 20

// CI is the result of the checks of a PR.
type CI struct {
	State CIState
	// Failed names the failed checks, such as "workflow / job", or "name" when
	// there is no workflow. No name is there twice, and there are at most 20.
	Failed []string
}

// CI returns the result of the checks. A job that ran more than once counts by
// its latest run, or by all of its latest runs when they started at the same time.
// When Checks.More is set, a check that is missing here could change the result.
func (c Checks) CI() CI {
	latest := c.latest()
	if len(latest) == 0 {
		return CI{State: CINone}
	}
	ci := CI{State: CIPass}
	for _, check := range latest {
		switch {
		case check.failed():
			ci.State = CIFail
			if title := check.title(); title != "" && len(ci.Failed) < maxFailed && !slices.Contains(ci.Failed, title) {
				ci.Failed = append(ci.Failed, title)
			}
		case check.pending() && ci.State == CIPass:
			ci.State = CIPending
		}
	}
	return ci
}

// latest returns the latest run of each check. Runs that started at the same time
// all stay, as in gh-pr-tools, so one of them that was cancelled makes CI fail.
func (c Checks) latest() []Check {
	type key struct{ workflow, name string }
	newest := map[key]Check{}
	for _, check := range c.List {
		k := key{check.Workflow, check.Name}
		if known, ok := newest[k]; !ok || check.startsAfter(known) {
			newest[k] = check
		}
	}
	return slices.DeleteFunc(slices.Clone(c.List), func(check Check) bool {
		return newest[key{check.Workflow, check.Name}].startsAfter(check)
	})
}
