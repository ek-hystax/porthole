package parity

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/google/go-cmp/cmp"
)

// Result is what a comparison found.
type Result struct {
	diff    string
	skipped []string // one line for each allowed difference that was there
}

// Same says that there is no difference, or only allowed ones.
func (r Result) Same() bool { return r.diff == "" }

// String is the report to show.
func (r Result) String() string {
	skipped := strings.Join(r.skipped, "\n")
	switch {
	case r.Same() && skipped == "":
		return "same"
	case r.Same():
		return "same, apart from what is allowed:\n" + skipped
	case skipped == "":
		return "different (-gh-pr-tools +porthole):\n" + r.diff
	}
	return "different (-gh-pr-tools +porthole):\n" + r.diff + "Not shown, because it is allowed:\n" + skipped
}

// CompareJSON compares two documents that --json printed. The order of keys and
// the generation time do not count, and the order of lists does. The report names
// each allowed difference that it skipped.
func CompareJSON(oldText, newText string, allowed ...Allowance) (Result, error) {
	return compareJSON(source{"gh-pr-tools", oldText}, source{"porthole", newText}, allowed)
}

func compareJSON(older, newer source, allowed []Allowance) (Result, error) {
	oldDoc, err := older.decode()
	if err != nil {
		return Result{}, err
	}
	newDoc, err := newer.decode()
	if err != nil {
		return Result{}, err
	}
	const generatedAt = "generatedAt"
	if has(oldDoc, generatedAt) && has(newDoc, generatedAt) {
		delete(oldDoc, generatedAt)
		delete(newDoc, generatedAt)
	}
	var result Result
	for _, a := range allowed {
		where := a.Skip(oldDoc, newDoc)
		if len(where) == 0 {
			continue
		}
		result.skipped = append(result.skipped, a.report(where))
	}
	result.diff = diffDocuments(oldDoc, newDoc)
	return result, nil
}

// report is the line about the difference, which was in these places.
func (a Allowance) report(where []string) string {
	until := ""
	if a.Until != "" {
		until = ", until " + a.Until
	}
	return fmt.Sprintf("- %s%s. %s: %s", a.Name, until, a.Reason, strings.Join(where, ", "))
}

func (s source) decode() (map[string]any, error) {
	var document map[string]any
	err := json.Unmarshal([]byte(s.text), &document)
	if err == nil && document == nil {
		err = errors.New("it is null")
	}
	if err != nil {
		return nil, fmt.Errorf("%s printed no JSON document: %w", s.name, err)
	}
	return document, nil
}

func has(object map[string]any, key string) bool {
	_, ok := object[key]
	return ok
}

// diffDocuments returns "" for equal documents. In a diff of the whole document
// a changed field does not say which PR it belongs to, so each PR gets its own.
func diffDocuments(oldDoc, newDoc map[string]any) string {
	whole := cmp.Diff(oldDoc, newDoc)
	if whole == "" {
		return ""
	}
	oldPRs, oldOK := prsByName(oldDoc)
	newPRs, newOK := prsByName(newDoc)
	if !oldOK || !newOK {
		return whole
	}
	var b strings.Builder
	section := func(name string, oldPart, newPart any) {
		if diff := cmp.Diff(oldPart, newPart); diff != "" {
			fmt.Fprintf(&b, "%s:\n%s", name, diff)
		}
	}
	section("document", without(oldDoc, "prs"), without(newDoc, "prs"))
	section("list of PRs", prNames(oldDoc), prNames(newDoc))
	for _, name := range prNames(oldDoc) {
		if newPR, ok := newPRs[name]; ok {
			section("PR "+name, oldPRs[name], newPR)
		}
	}
	if b.Len() == 0 {
		return whole // the parts missed something
	}
	return b.String()
}

// prsByName returns the PRs of a document by their names, such as "#7". It is not ok when
// that would lose something: the list is missing, or a PR has no number of its
// own.
func prsByName(document map[string]any) (map[string]map[string]any, bool) {
	list, ok := document["prs"].([]any)
	if !ok {
		return nil, false
	}
	byName := make(map[string]map[string]any, len(list))
	for _, item := range list {
		pr, _ := item.(map[string]any)
		if _, ok := pr["number"].(float64); !ok || byName[prName(pr)] != nil {
			return nil, false
		}
		byName[prName(pr)] = pr
	}
	return byName, true
}

// prNames returns the PRs in their order, such as "#7".
func prNames(document map[string]any) []string {
	names := []string{} // cmp shortens a diff with nil, and then not every PR is named
	for _, pr := range prs(document) {
		names = append(names, prName(pr))
	}
	return names
}

func prName(pr map[string]any) string { return fmt.Sprintf("#%.0f", pr["number"]) }

// prs returns the PRs of a document that have the form of one.
func prs(document map[string]any) []map[string]any {
	list, _ := document["prs"].([]any)
	var found []map[string]any
	for _, item := range list {
		if pr, ok := item.(map[string]any); ok {
			found = append(found, pr)
		}
	}
	return found
}

func without(object map[string]any, key string) map[string]any {
	rest := maps.Clone(object)
	delete(rest, key)
	return rest
}
