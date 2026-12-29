package replay_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ek-hystax/porthole/internal/config"
)

var (
	emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+-]+@([A-Za-z0-9-]+\.)+[A-Za-z]{2,}`)
	sitePattern  = regexp.MustCompile(`[A-Za-z0-9-]+\.atlassian\.net`)
)

// TestNoRealDataInTestdata reads every testdata directory of the repository.
func TestNoRealDataInTestdata(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatal(err)
	}
	read := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !slices.Contains(strings.Split(filepath.ToSlash(path), "/"), "testdata") {
			return err
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		read++
		if config.TokenPattern.Match(text) {
			t.Errorf("%s holds a token", path)
		}
		for _, email := range emailPattern.FindAllString(string(text), -1) {
			if !strings.HasSuffix(email, "@example.com") && email != "git@github.com" {
				t.Errorf("%s holds the email address %s", path, email)
			}
		}
		for _, site := range sitePattern.FindAllString(string(text), -1) {
			if site != "yourorg.atlassian.net" {
				t.Errorf("%s holds the Jira site %s", path, site)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if read == 0 {
		t.Error("found no testdata")
	}
}
