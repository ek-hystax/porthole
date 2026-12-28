package config_test

import (
	"path/filepath"
	"testing"

	"github.com/ek-hystax/porthole/internal/config"
)

func TestPath(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	xdg := t.TempDir()
	appData := t.TempDir()
	custom := filepath.Join(t.TempDir(), "custom.yaml")
	unix := filepath.Join(home, ".config", "porthole", "config.yaml")
	tests := map[string]struct {
		goos string
		env  map[string]string
		want string
	}{
		"Linux": {"linux", map[string]string{"HOME": home}, unix},
		"macOS": {"darwin", map[string]string{"HOME": home}, unix},
		"Windows": {
			"windows",
			map[string]string{"HOME": home, "AppData": appData},
			filepath.Join(appData, "porthole", "config.yaml"),
		},
		"XDG_CONFIG_HOME moves it on Linux": {
			"linux",
			map[string]string{"HOME": home, "XDG_CONFIG_HOME": xdg},
			filepath.Join(xdg, "porthole", "config.yaml"),
		},
		"XDG_CONFIG_HOME moves it on macOS": {
			"darwin",
			map[string]string{"HOME": home, "XDG_CONFIG_HOME": xdg},
			filepath.Join(xdg, "porthole", "config.yaml"),
		},
		"XDG_CONFIG_HOME does nothing on Windows": {
			"windows",
			map[string]string{"AppData": appData, "XDG_CONFIG_HOME": xdg},
			filepath.Join(appData, "porthole", "config.yaml"),
		},
		"PORTHOLE_CONFIG wins on Linux": {
			"linux", map[string]string{"HOME": home, "XDG_CONFIG_HOME": xdg, "PORTHOLE_CONFIG": custom}, custom,
		},
		"PORTHOLE_CONFIG wins on Windows": {
			"windows", map[string]string{"AppData": appData, "PORTHOLE_CONFIG": custom}, custom,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := config.Path(tt.goos, getenv(tt.env))
			if err != nil || got != tt.want {
				t.Errorf("Path() = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestPathFailsWhenItHasNoDirectoryToStartFrom(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		goos string
		env  map[string]string
	}{
		"no HOME":                    {"linux", nil},
		"no AppData":                 {"windows", nil},
		"a relative XDG_CONFIG_HOME": {"linux", map[string]string{"HOME": t.TempDir(), "XDG_CONFIG_HOME": "conf"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got, err := config.Path(tt.goos, getenv(tt.env)); err == nil {
				t.Errorf("Path() = %q, want an error", got)
			}
		})
	}
}
