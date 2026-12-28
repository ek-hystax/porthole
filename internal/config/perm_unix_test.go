//go:build unix

package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ek-hystax/porthole/internal/config"
)

func TestReadableByOthers(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		mode os.FileMode
		want bool
	}{
		"owner only":                  {0o600, false},
		"group can read":              {0o640, true},
		"others can read":             {0o604, true},
		"group can write, not read":   {0o620, false},
		"everyone can read":           {0o644, true},
		"owner can only read as well": {0o400, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, tt.mode); err != nil {
				t.Fatal(err)
			}
			if got := config.ReadableByOthers(path); got != tt.want {
				t.Errorf("ReadableByOthers(%s) = %t, want %t", tt.mode, got, tt.want)
			}
		})
	}
}

func TestReadableByOthersFollowsASymlink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path, link := filepath.Join(dir, "real.yaml"), filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if config.ReadableByOthers(link) {
		t.Error("ReadableByOthers() = true for a link to a file only its owner can read")
	}
}

func TestAMissingFileIsNotReadableByOthers(t *testing.T) {
	t.Parallel()
	if config.ReadableByOthers(filepath.Join(t.TempDir(), "config.yaml")) {
		t.Error("ReadableByOthers() = true for a file that does not exist")
	}
}
