package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ek-hystax/porthole/internal/config"
)

func newProfileCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "profile",
		Short: "Show the profiles in the config file",
		// Without this, "profile nope" prints help and exits with 0.
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newProfileListCmd(app), newProfileShowCmd(app))
	return cmd
}

func newProfileListCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the profiles and mark the current one",
		Long:  "List the profiles and mark the current one: the one given with --profile, else the one whose repo matches the git checkout you are in.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			file, err := app.loadConfig(cmd)
			if err != nil {
				return err
			}
			current, err := app.pickProfile(cmd, file)
			if err != nil {
				if cmd.Flag(profileFlag).Changed {
					return err
				}
				// Being outside every profile's checkout is normal for a list.
				// Anything else is worth a warning.
				if e, ok := errors.AsType[*noProfileError](err); !ok || e.ambiguous {
					app.warn(cmd, "%v", err)
				}
			}
			for _, name := range file.Profiles() {
				if name == current.Name {
					name += " (current)"
				}
				fmt.Fprintln(app.Stdout, name)
			}
			return nil
		},
	}
}

func newProfileShowCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "show [NAME]",
		Short: "Print the settings of a profile, without its tokens",
		Long:  "Print the settings of a profile as Porthole uses them, after the environment, the shared settings and the defaults are applied, with the GitHub login and where the GitHub token came from. Tokens print as \"(set)\". Without NAME it shows the current profile.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			file, err := app.loadConfig(cmd)
			if err != nil {
				return err
			}
			var profile config.Profile
			if len(args) == 1 {
				if flag := cmd.Flag(profileFlag); flag.Changed && flag.Value.String() != args[0] {
					return fmt.Errorf("asked for two profiles, %q and %q. Give one", args[0], flag.Value.String())
				}
				profile, err = file.Profile(args[0])
			} else {
				profile, err = app.pickProfile(cmd, file)
			}
			if err != nil {
				return err
			}
			report, err := app.loadProfileReport(cmd.Context(), profile.Settings(config.Flags{}, app.Getenv))
			// The settings help to see why GitHub does not work, so print them also
			// when it fails.
			printProfileReport(app.Stdout, report)
			return err
		},
	}
}

// profileReport is what "profile show" prints.
type profileReport struct {
	settings config.Settings
	login    string // the GitHub login, or "" when it is not known
}

// loadProfileReport finds the GitHub token and login that go with the settings.
// With an error, the report has what was found until then.
func (a *App) loadProfileReport(ctx context.Context, s config.Settings) (profileReport, error) {
	client, err := a.connectGitHub(ctx, &s)
	if err != nil {
		return profileReport{settings: s}, err
	}
	login, err := gitHubLogin(ctx, client, s)
	return profileReport{s, login}, err
}

// printProfileReport prints one value per line. A setting is named as in the
// config file.
func printProfileReport(w io.Writer, report profileReport) {
	s := report.settings
	line := func(name string, value any) {
		if value == "" {
			value = "(not set)"
		}
		fmt.Fprintf(w, "%s: %v\n", name, value)
	}
	line("profile", s.Profile)
	line("repo", s.Repo)
	line("org", s.Org)
	line("username", s.Username)
	line("jira_prefix", s.JiraPrefix)
	line("approval_threshold", s.ApprovalThreshold)
	line("thread_watch_users", strings.Join(s.ThreadWatchUsers, ", "))
	line("track", strings.Join(s.Track, ", "))
	line("github.login", cmp.Or(report.login, "(unknown)"))
	line("github.token", s.GitHub.Token)
	line("github.token_source", string(s.GitHubTokenSource))
	line("github.user", s.GitHub.User)
	line("jira.site", s.Jira.Site)
	line("jira.email", s.Jira.Email)
	line("jira.token", s.Jira.Token)
	line("preferences.include_drafts", s.IncludeDrafts)
	line("preferences.short_links", s.ShortLinks)
	line("preferences.short_labels", s.ShortLabels)
	line("preferences.watch_interval", shortDuration(s.WatchInterval))
	line("preferences.team_cache", shortDuration(s.TeamCache))
	handles := make([]string, 0, len(s.TelegramHandles))
	for _, login := range slices.Sorted(maps.Keys(s.TelegramHandles)) {
		handles = append(handles, login+"="+s.TelegramHandles[login])
	}
	line("telegram_handles", strings.Join(handles, ", "))
}

// shortDuration prints 1h30m where Go prints 1h30m0s.
func shortDuration(d time.Duration) string {
	text := d.String()
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}
	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}
	return text
}
