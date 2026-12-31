package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ek-hystax/porthole/internal/config"
	"github.com/ek-hystax/porthole/internal/gitrepo"
)

const profileFlag = "profile"

// configPath returns the path of the config file.
func (a *App) configPath() (string, error) {
	path, err := config.Path(runtime.GOOS, a.Getenv)
	if err != nil {
		return "", err
	}
	// On Windows \cfg\x.yaml and C:x.yaml are not absolute, but they do not start
	// at the current directory either.
	if !filepath.IsAbs(path) && filepath.VolumeName(path) == "" && !os.IsPathSeparator(path[0]) {
		// Not filepath.Join, which turns link/../x.yaml into x.yaml. When link is a
		// symlink, that is another file.
		if a.Dir != "" {
			path = a.Dir + string(filepath.Separator) + path
		}
	}
	return path, nil
}

// warnAboutConfigFile warns when other users can read the config file.
func (a *App) warnAboutConfigFile(cmd *cobra.Command, path string) {
	if config.ReadableByOthers(path) {
		a.warn(cmd, "other users on this machine can read %s, which may hold tokens. To fix it, run: chmod 600 %s", path, shellQuote(path))
	}
}

// loadConfig reads the config file, and warns when other users can read it.
func (a *App) loadConfig(cmd *cobra.Command) (*config.File, error) {
	path, err := a.configPath()
	if err != nil {
		return nil, err
	}
	a.warnAboutConfigFile(cmd, path)
	file, err := config.Load(path)
	name := cmd.Root().Name()
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("there is no config file at %s. Run \"%s init\" to create it", path, name)
	case errors.Is(err, config.ErrEmpty):
		return nil, fmt.Errorf("the config file %s is empty. Run \"%s init\" to fill it in", path, name)
	case err != nil:
		return nil, err
	case len(file.Profiles()) == 0:
		return nil, fmt.Errorf("the config file %s has no profiles. Run \"%s init\" to get one", path, name)
	}
	return file, nil
}

// shellQuote quotes text for a POSIX shell, so that a $ in it stays a $.
func shellQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

func (a *App) warn(cmd *cobra.Command, format string, args ...any) {
	fmt.Fprintf(a.Stderr, "%s: warning: %s\n", cmd.Root().Name(), fmt.Sprintf(format, args...))
}

// noProfileError means that --profile was not given and the current checkout
// does not lead to one profile.
type noProfileError struct {
	reason    string
	profiles  []string
	ambiguous bool
}

func (e *noProfileError) Error() string {
	return fmt.Sprintf("%s. Pick a profile with --profile NAME. Profiles: %s", e.reason, strings.Join(e.profiles, ", "))
}

// pickProfile returns the profile named by --profile, else the one whose repo
// is a GitHub repo of the current checkout. Of several remotes, the first that
// has a profile counts.
func (a *App) pickProfile(cmd *cobra.Command, file *config.File) (config.Profile, error) {
	if flag := cmd.Flag(profileFlag); flag.Changed {
		name := flag.Value.String()
		if name == "" {
			return config.Profile{}, fmt.Errorf("--profile needs a name. Profiles: %s", strings.Join(file.Profiles(), ", "))
		}
		return file.Profile(name)
	}
	repos, err := gitrepo.GitHubRepos(a.Dir)
	if errors.Is(err, gitrepo.ErrNotCheckout) || errors.Is(err, gitrepo.ErrNoGitHubRemote) {
		return config.Profile{}, &noProfileError{reason: err.Error(), profiles: file.Profiles()}
	}
	if err != nil {
		return config.Profile{}, fmt.Errorf("%w. Pick a profile with --profile NAME", err)
	}
	for _, repo := range repos {
		switch names := file.ProfilesFor(repo); len(names) {
		case 0:
		case 1:
			return file.Profile(names[0])
		default:
			return config.Profile{}, &noProfileError{
				reason:    fmt.Sprintf("more than one profile has the repo of this checkout, %s", repo),
				profiles:  names,
				ambiguous: true,
			}
		}
	}
	reason := "no profile has the repo of this checkout, "
	if len(repos) > 1 {
		reason = "no profile has a repo of this checkout: "
	}
	return config.Profile{}, &noProfileError{reason: reason + strings.Join(repos, ", "), profiles: file.Profiles()}
}
