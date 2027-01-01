package config

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

// ErrEmpty means the config file holds no settings at all.
var ErrEmpty = errors.New("the config file is empty")

// parse reads the YAML tree by hand instead of decoding into structs. The
// library's own errors name Go types and quote values, which may be tokens, and
// a decoded struct no longer knows its line numbers.
func parse(data []byte) (*File, []problem, error) {
	loader, err := yaml.NewLoader(bytes.NewReader(data))
	if err != nil {
		return nil, nil, fmt.Errorf("start the YAML reader: %w", err)
	}
	var doc, second yaml.Node
	if err := loader.Load(&doc); errors.Is(err, io.EOF) {
		return nil, nil, ErrEmpty
	} else if err != nil {
		return nil, []problem{syntaxProblem(err)}, nil
	}
	var r reader
	if err := loader.Load(&second); err == nil {
		r.report(&second, `the file must hold one YAML document, remove this "---" and merge what is below it`)
	} else if !errors.Is(err, io.EOF) {
		r.problems = append(r.problems, syntaxProblem(err))
	}
	root := doc.Content[0]
	if isNull(root) {
		if len(r.problems) > 0 {
			return nil, r.problems, nil
		}
		return nil, nil, ErrEmpty
	}
	file := r.file(root)
	r.findTokens(file)
	slices.SortStableFunc(r.problems, func(a, b problem) int { return cmp.Compare(a.line, b.line) })
	return file, r.problems, nil
}

// syntaxProblem describes a file that is not YAML. The library stops at the
// first such error. Its message is matched but not printed, because some of
// them quote the file.
func syntaxProblem(err error) problem {
	load, ok := errors.AsType[*yaml.LoadError](err)
	if !ok {
		return problem{0, "this is not a readable YAML file"}
	}
	line := load.Mark.Line
	switch {
	case load.Stage == yaml.ReaderStage:
		return problem{line, "the file has characters that are not text. Save it as UTF-8"}
	case load.ContextMsg == "while scanning a quoted scalar":
		return problem{load.ContextMark.Line, `the quoted value that starts here is not closed, or has a \ that needs doubling`}
	case strings.HasPrefix(load.Message, "found incompatible YAML document"):
		return problem{line, "remove the line that starts with %YAML"}
	case strings.HasPrefix(load.Message, "unknown anchor"):
		return problem{line, "put quotes around a value that starts with *"}
	case strings.HasPrefix(load.Message, "mapping values are not allowed"):
		return problem{line, `a ":" is out of place on this line or above it. Put a space after the colon of each key, and quotes around a value that contains ": "`}
	case strings.HasPrefix(load.Message, "found character that cannot start"):
		return problem{line, "a character here is not allowed. Indent with spaces and not tabs, and put quotes around a value that starts with @, % or `"}
	default:
		return problem{line, "this is not valid YAML. Check the indentation, quotes and brackets here and above"}
	}
}

// reader turns YAML nodes into a File and collects every problem on the way.
type reader struct {
	problems []problem
	reported map[report]bool
	printed  []printed
}

type report struct {
	line, column int
	text         string
}

// printed is a value that "profile show" or "profile list" prints.
type printed struct {
	at   *yaml.Node
	name string // what an error calls the value
	text string
}

// report adds a problem at a node, once. A block that several aliases point to
// is read several times.
func (r *reader) report(at *yaml.Node, format string, args ...any) {
	key := report{at.Line, at.Column, fmt.Sprintf(format, args...)}
	if r.reported[key] {
		return
	}
	if r.reported == nil {
		r.reported = map[report]bool{}
	}
	r.reported[key] = true
	r.problems = append(r.problems, problem{key.line, key.text})
}

func (r *reader) hasProblem(at *yaml.Node) bool {
	for key := range r.reported {
		if key.line == at.Line && key.column == at.Column {
			return true
		}
	}
	return false
}

// TokenPattern matches the start of a GitHub or Atlassian token. The recorder
// of package replay and its scan of the test data use it too, so a new form of
// token is added once.
var TokenPattern = regexp.MustCompile(`gh[a-z]_[A-Za-z0-9]{16}|github_pat_[A-Za-z0-9]{16}|AT[A-Z]TT[A-Za-z0-9]{8}`)

// findTokens reports each printed value that holds a token: one with a known
// form, or one that is in the file as a token too. A value that already has a
// problem gets no second one.
func (r *reader) findTokens(file *File) {
	var tokens []string
	add := func(g *GitHub, j *Jira) {
		if g != nil {
			tokens = append(tokens, string(g.Token))
		}
		if j != nil {
			tokens = append(tokens, string(j.Token))
		}
	}
	add(file.github, file.jira)
	for _, p := range file.profiles {
		add(p.github, p.jira)
	}
	// Any short text can be part of another by chance.
	tokens = slices.DeleteFunc(tokens, func(token string) bool { return len(token) < 8 })
	for _, p := range r.printed {
		if r.hasProblem(p.at) {
			continue
		}
		if TokenPattern.MatchString(p.text) ||
			slices.ContainsFunc(tokens, func(token string) bool { return strings.Contains(p.text, token) }) {
			r.report(p.at, `%s holds a token. Tokens belong only in "token"`, p.name)
		}
	}
}

// field is a key that a block may have, and what to do with its value.
type field struct {
	name string
	read func(name string, value *yaml.Node)
}

func (r *reader) file(root *yaml.Node) *File {
	file := &File{profiles: map[string]profile{}}
	if root.Kind != yaml.MappingNode {
		r.report(root, `the file must hold "key: value" lines`)
		return file
	}
	r.block("", root, []field{
		{"github", r.github(&file.github)},
		{"jira", r.jira(&file.jira)},
		{"preferences", func(name string, value *yaml.Node) {
			p := &file.preferences
			r.block(name, value, []field{
				{"include_drafts", r.boolean(&p.includeDrafts)},
				{"short_links", r.boolean(&p.shortLinks)},
				{"short_labels", r.boolean(&p.shortLabels)},
				{"watch_interval", r.duration(&p.watchInterval, func(d time.Duration) string {
					if d < MinWatchInterval {
						return fmt.Sprintf("must be %s or longer", MinWatchInterval)
					}
					return ""
				})},
				{"team_cache", r.duration(&p.teamCache, func(d time.Duration) string {
					if d < 0 {
						return "must be 0 or longer"
					}
					return ""
				})},
			})
		}},
		{"telegram_handles", func(name string, value *yaml.Node) {
			file.telegramHandles = map[string]string{}
			r.pairs(name, value, func(key, value *yaml.Node) {
				if !loginPattern.MatchString(key.Value) {
					r.report(key, "each key here must be a GitHub login")
				}
				r.printed = append(r.printed, printed{key, "this key", key.Value})
				var handle string
				if r.matching(&handle, handlePattern, "a Telegram username without the @")(key.Value, value); handle != "" {
					file.telegramHandles[key.Value] = handle
				}
			})
		}},
		{"profiles", func(name string, value *yaml.Node) {
			r.pairs(name, value, func(key, value *yaml.Node) {
				switch {
				case key.Value == "":
					r.report(key, "a profile needs a name")
				case !profilePattern.MatchString(key.Value):
					r.report(key, "a profile name must have only letters, digits, ., _ and -, and at most 39 characters")
				}
				r.printed = append(r.printed, printed{key, "this profile name", key.Value})
				file.profiles[key.Value] = r.profile(key, value)
			})
		}},
	})
	return file
}

// "profile show" prints every setting but the tokens, and a user can paste a
// token into the wrong one. These patterns and findTokens catch most of that.
// What stays possible is a Jira token of 24 characters, the old form, that is
// only in the wrong place: it looks like a login.
//
// An underscore in a login is real: GitHub adds one for enterprise managed
// users.
var (
	loginPattern      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,39}$`)
	watchedPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,39}(?i:\[bot\])?$`)
	profilePattern    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,39}$`)
	repoPattern       = regexp.MustCompile(`^[A-Za-z0-9_-]{1,39}/[A-Za-z0-9._-]{1,100}$`)
	emailPattern      = regexp.MustCompile(`^[^\s@:/]+@[^\s@:/]+$`)
	handlePattern     = regexp.MustCompile(`^[A-Za-z0-9_]{1,32}$`)
	jiraPrefixPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,19}$`)
	prNumberPattern   = regexp.MustCompile(`^#?([1-9][0-9]{0,9})$`)
	ticketPattern     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,19}-[0-9]{1,10}$`)
	prLinkPattern     = regexp.MustCompile(`^(?i:https?://)?(?i:www\.)?(?i:github\.com)/([A-Za-z0-9_-]{1,39}/[A-Za-z0-9._-]{1,100}/pull/)([1-9][0-9]{0,9})(?:[/?#].*)?$`)
)

// TrackEntry checks a PR number, a ticket key, or a link to a PR or a ticket. Of a link it
// keeps only the part that names one of them. The command "track" reads its arguments with
// this too, so that they and the "track" list of a profile have the same forms.
func TrackEntry(text string) (string, bool) {
	// GitHub has no larger numbers. The patterns leave out a negative one, for which it would
	// refuse the whole query, with all the other PRs in it.
	fits := func(number string) bool {
		_, err := strconv.ParseInt(number, 10, 32)
		return err == nil
	}
	if m := prLinkPattern.FindStringSubmatch(text); m != nil {
		return "https://github.com/" + m[1] + m[2], fits(m[2])
	}
	if m := prNumberPattern.FindStringSubmatch(text); m != nil {
		return text, fits(m[1])
	}
	if link, err := url.Parse(text); err == nil && (link.Scheme == "https" || link.Scheme == "http") {
		// The link to a ticket on a Jira board has the key as a parameter.
		text = cmp.Or(link.Query().Get("selectedIssue"), path.Base(link.Path))
	}
	return text, ticketPattern.MatchString(text)
}

func watchedLogin(text string) (string, bool) {
	return text, watchedPattern.MatchString(text)
}

func (r *reader) profile(key, value *yaml.Node) profile {
	var p profile
	missing := true
	if !isNull(value) {
		r.block(key.Value, value, []field{
			{"repo", func(name string, value *yaml.Node) {
				r.text(&p.repo)(name, value)
				switch {
				case p.repo == "":
				case !repoPattern.MatchString(p.repo):
					r.report(value, "%s must look like owner/name", label(name))
				case strings.HasSuffix(p.repo, ".git"):
					r.report(value, "%s must not end in .git", label(name))
				}
				r.printed = append(r.printed, printed{value, label(name), p.repo})
				missing = value.Kind == yaml.ScalarNode && strings.TrimSpace(value.Value) == ""
			}},
			{"org", r.matching(&p.org, loginPattern, "the login of a GitHub organization or user")},
			{"username", r.login(&p.username)},
			{"jira_prefix", r.matching(&p.jiraPrefix, jiraPrefixPattern, "a Jira project key such as PROJ")},
			{"approval_threshold", r.threshold(&p.approvalThreshold)},
			{"thread_watch_users", r.list(&p.threadWatchUsers, watchedLogin, "a GitHub login")},
			{"track", r.list(&p.track, TrackEntry, "a PR number, a PR link or a Jira ticket")},
			{"github", r.github(&p.github)},
			{"jira", r.jira(&p.jira)},
		})
	}
	if missing && !hasMergeKey(value) && (value.Kind == yaml.MappingNode || isNull(value)) {
		r.report(key, `"repo" is missing from this profile`)
	}
	return p
}

func (r *reader) github(target **GitHub) func(string, *yaml.Node) {
	return func(name string, value *yaml.Node) {
		var g GitHub
		last := value // the value of the later of the two keys
		noteLine := func(read func(string, *yaml.Node)) func(string, *yaml.Node) {
			return func(name string, value *yaml.Node) {
				read(name, value)
				last = value
			}
		}
		r.block(name, value, []field{
			{"token", noteLine(r.text((*string)(&g.Token)))},
			{"user", noteLine(r.login(&g.User))},
		})
		if g.Token != "" && g.User != "" {
			r.report(last, `%s takes "token" or "user", not both`, label(name))
		}
		*target = &g
	}
}

func (r *reader) jira(target **Jira) func(string, *yaml.Node) {
	return func(name string, value *yaml.Node) {
		var j Jira
		r.block(name, value, []field{
			{"site", func(name string, value *yaml.Node) {
				r.text(&j.Site)(name, value)
				if j.Site != "" && !isSite(j.Site) {
					r.report(value, "%s must be an https address such as https://yourorg.atlassian.net, without a login or anything after a ? or #", label(name))
				}
				r.printed = append(r.printed, printed{value, label(name), j.Site})
			}},
			{"email", r.matching(&j.Email, emailPattern, "an email address")},
			{"token", r.text((*string)(&j.Token))},
		})
		*target = &j
	}
}

// isSite reports whether text is a web address without a login or parameters.
// It must be https, because the Jira token is sent there.
func isSite(text string) bool {
	u, err := url.Parse(text)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" &&
		u.User == nil && !strings.ContainsAny(text, "?#")
}

// block reads a mapping whose keys are known. A key with no value counts as not
// set, so that a user can comment out everything below it.
func (r *reader) block(name string, node *yaml.Node, fields []field) {
	r.pairs(name, node, func(key, value *yaml.Node) {
		i := slices.IndexFunc(fields, func(f field) bool { return f.name == key.Value })
		if i < 0 {
			names := make([]string, len(fields))
			for i, f := range fields {
				names[i] = f.name
			}
			unknown := "unknown key"
			if printableKey.MatchString(key.Value) {
				unknown += " " + label(key.Value)
			}
			r.report(key, "%s, expected one of: %s", unknown, strings.Join(names, ", "))
			return
		}
		if !isNull(value) {
			fields[i].read(key.Value, value)
		}
	})
}

// pairs calls visit for each key and value of a mapping, and reports duplicate
// keys. It visits a duplicate too, so that problems inside it are reported.
func (r *reader) pairs(name string, node *yaml.Node, visit func(key, value *yaml.Node)) {
	if node.Kind != yaml.MappingNode {
		r.report(node, `%s must hold "key: value" lines`, label(name))
		return
	}
	lines := map[string]int{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		// An alias as a key is not followed: it may point to a token, and keys are
		// printed.
		key, value := node.Content[i], follow(node.Content[i+1])
		if key.Kind != yaml.ScalarNode {
			r.report(key, "a key must be plain text")
			continue
		}
		if isMergeKey(key) {
			r.report(key, `"<<" is not supported here, write the settings out`)
			continue
		}
		if line, ok := lines[key.Value]; ok {
			r.report(key, "%s is already set on line %d", label(key.Value), line)
		} else {
			lines[key.Value] = key.Line
		}
		visit(key, value)
	}
}

// printableKey matches what could be a misspelled key. Flow style can turn a
// token into a key, as in {token:abc}, and tokens have digits or are long.
var printableKey = regexp.MustCompile(`^[A-Za-z_-]{1,23}$`)

// label returns the key in quotes, or "this key" when it may be a token.
func label(key string) string {
	if !printableKey.MatchString(key) {
		return "this key"
	}
	return fmt.Sprintf("%q", key)
}

// text reads a string. A whole number counts as one, so that a login such as
// 12345 needs no quotes.
func (r *reader) text(target *string) func(string, *yaml.Node) {
	return func(name string, value *yaml.Node) {
		switch {
		case value.Kind != yaml.ScalarNode:
			r.report(value, "%s must be a single value", label(name))
		case isNull(value):
		case !isText(value):
			r.report(value, "%s must be text, put quotes around it", label(name))
		default:
			*target = strings.TrimSpace(value.Value)
		}
	}
}

// matching reads text that fits a pattern. what names such a text.
func (r *reader) matching(target *string, pattern *regexp.Regexp, what string) func(string, *yaml.Node) {
	return func(name string, value *yaml.Node) {
		r.text(target)(name, value)
		if *target != "" && !pattern.MatchString(*target) {
			r.report(value, "%s must be %s", label(name), what)
		}
		r.printed = append(r.printed, printed{value, label(name), *target})
	}
}

func (r *reader) login(target *string) func(string, *yaml.Node) {
	return r.matching(target, loginPattern, "a GitHub login")
}

// list reads a list of texts. check returns the text to keep and whether it is
// valid. what names a valid text.
func (r *reader) list(target *[]string, check func(string) (string, bool), what string) func(string, *yaml.Node) {
	return func(name string, value *yaml.Node) {
		if value.Kind != yaml.SequenceNode {
			r.report(value, "%s must be a list such as [first, second]", label(name))
			return
		}
		for i, item := range value.Content {
			item := follow(item)
			itemName := fmt.Sprintf("%s item %d", label(name), i+1)
			if item.Kind != yaml.ScalarNode || isNull(item) || !isText(item) {
				r.report(item, "%s must be text or a whole number", itemName)
				continue
			}
			text, ok := check(strings.TrimSpace(item.Value))
			if !ok {
				r.report(item, "%s must be %s", itemName, what)
				continue
			}
			r.printed = append(r.printed, printed{item, itemName, text})
			*target = append(*target, text)
		}
	}
}

func (r *reader) boolean(target **bool) func(string, *yaml.Node) {
	return func(name string, value *yaml.Node) {
		var b bool
		// Decode alone also takes the text "yes" and "on".
		if err := value.Decode(&b); err != nil || value.ShortTag() != "!!bool" {
			r.report(value, "%s must be true or false", label(name))
			return
		}
		*target = &b
	}
}

func (r *reader) threshold(target **int) func(string, *yaml.Node) {
	return func(name string, value *yaml.Node) {
		var n int
		if err := value.Decode(&n); err != nil || value.ShortTag() != "!!int" {
			r.report(value, "%s must be a whole number", label(name))
			return
		}
		if n < 1 {
			r.report(value, "%s must be 1 or more", label(name))
			return
		}
		*target = &n
	}
}

// duration reads a duration. check returns what is wrong with it, or "".
func (r *reader) duration(target **time.Duration, check func(time.Duration) string) func(string, *yaml.Node) {
	return func(name string, value *yaml.Node) {
		d, err := time.ParseDuration(value.Value)
		if value.Kind != yaml.ScalarNode || !isText(value) || err != nil {
			r.report(value, "%s must be a duration such as 5m or 1h30m", label(name))
			return
		}
		if wrong := check(d); wrong != "" {
			r.report(value, "%s %s", label(name), wrong)
			return
		}
		*target = &d
	}
}

// follow returns the node an alias such as *work points to, or the node itself.
// The result has the position of the alias, because that is where a value of the
// wrong kind has to be fixed. What is inside a block keeps its own lines.
func follow(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode {
		target := *node.Alias
		target.Line, target.Column = node.Line, node.Column
		return &target
	}
	return node
}

func isMergeKey(key *yaml.Node) bool {
	return key.Kind == yaml.ScalarNode && key.ShortTag() == "!!merge"
}

// hasMergeKey reports whether a mapping has a "<<", which may bring in keys that
// seem to be missing.
func hasMergeKey(node *yaml.Node) bool {
	return node.Kind == yaml.MappingNode && slices.ContainsFunc(node.Content, isMergeKey)
}

func isNull(node *yaml.Node) bool {
	return node.Kind == yaml.ScalarNode && node.ShortTag() == "!!null"
}

// isText reports whether a scalar is text or a whole number. YAML reads an
// unquoted true, 1.5 or 2026-01-31 as another type.
func isText(node *yaml.Node) bool {
	return node.ShortTag() == "!!str" || node.ShortTag() == "!!int"
}
