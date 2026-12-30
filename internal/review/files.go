package review

// Files says how many files of a PR the user has marked as viewed.
type Files struct {
	Viewed  int  // among the listed ones
	Listed  int  // how many files were looked at
	Changed int  // how many files the PR changes
	More    bool // not every file was looked at, so more may be viewed
}

// Total is the number of files in the PR. A complete list says it best. Without
// one, it is what the PR says about itself.
func (f Files) Total() int {
	if f.More {
		return f.Changed
	}
	return f.Listed
}
