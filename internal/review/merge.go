package review

// Size is how much a PR changes.
type Size struct {
	Files          int
	Added, Deleted int // lines
}

// Merge is what the code host says about merging a PR.
type Merge struct {
	Conflict bool // the PR conflicts with the branch it goes into
	// Status is the state apart from that, in the words of the code host.
	Status MergeState
}

// MergeState says whether a PR can be merged. The code host has more of them than are
// named here.
type MergeState string

// The states that a table marks.
const (
	MergeConflict MergeState = "conflict" // which is Merge.Conflict and no Status
	MergeDirty    MergeState = "dirty"    // no clean merge commit can be made
	MergeBlocked  MergeState = "blocked"
	MergeBehind   MergeState = "behind"
	MergeUnstable MergeState = "unstable" // a check that is not required fails
	MergeClean    MergeState = "clean"
)

// State returns the status, or MergeConflict, which goes before it.
func (m Merge) State() MergeState {
	if m.Conflict {
		return MergeConflict
	}
	return m.Status
}
