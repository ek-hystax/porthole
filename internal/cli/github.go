package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/ek-hystax/porthole/internal/config"
	"github.com/ek-hystax/porthole/internal/github"
)

// connectGitHub returns a client for the account of the settings. When the
// settings have no token, it asks gh for one and adds it to them. It sends no
// request.
func (a *App) connectGitHub(ctx context.Context, s *config.Settings) (*github.Client, error) {
	if s.GitHub.Token == "" {
		token, err := a.GHToken(ctx, s.GitHub.User)
		if err != nil {
			return nil, noTokenError(s.GitHub.User, s.GitHubOwnBlock, err)
		}
		s.GitHub.Token, s.GitHubTokenSource = config.Token(token), config.TokenFromGH
	}
	client := github.New(github.Options{
		Transport: a.HTTP,
		Now:       a.Now,
		Token:     string(s.GitHub.Token),
		TokenName: tokenName(s.GitHubTokenSource),
		ScopeFix:  scopeFix(s.GitHubTokenSource, s.GitHub.User),
	})
	if a.connected != nil {
		a.connected(client)
	}
	return client, nil
}

// gitHubLogin returns the username of the profile, else the login the token
// belongs to.
func gitHubLogin(ctx context.Context, client *github.Client, s config.Settings) (string, error) {
	if s.Username != "" {
		return s.Username, nil
	}
	return client.Viewer(ctx)
}

// tokenName is what errors call a token.
func tokenName(source config.TokenSource) string {
	switch source {
	case config.TokenFromEnvironment:
		return "the token from GH_TOKEN or GITHUB_TOKEN"
	case config.TokenFromProfile:
		return `the token from the "github" block of the profile`
	case config.TokenFromConfig:
		return `the token from the top-level "github" block of the config file`
	case config.TokenFromGH:
		return "the token from gh"
	}
	return "the token"
}

// scopeFix says how to give a token the scopes it lacks. user is the gh account
// the config file asks for, if any.
func scopeFix(source config.TokenSource, user string) string {
	const refresh = `"gh auth refresh --hostname github.com --scopes repo,read:org"`
	switch {
	case source != config.TokenFromGH:
		return "Add what is missing to the token in the developer settings of GitHub, or make a new token"
	case user != "":
		// gh refreshes only the account that is active.
		return fmt.Sprintf(`Run "gh auth switch --hostname github.com --user %s", then %s`, user, refresh)
	}
	return "Run " + refresh
}

// noTokenError explains why gh gave no token. user is the account the config
// file asks for, or "" when gh was only the last place to look. ownBlock says
// that the profile has its own "github" block.
func noTokenError(user string, ownBlock bool, err error) error {
	if user != "" {
		switch {
		case errors.Is(err, github.ErrNoGH):
			return fmt.Errorf(`the config file asks for the token of the gh account %s, but %w. Install gh, or put a "token" in the "github" block in place of "user"`, user, err)
		case errors.Is(err, github.ErrNoGHLogin):
			return fmt.Errorf(`%w as %s, the account in the config file. "gh auth status" lists the accounts it has, and "gh auth login" adds one`, err, user)
		default:
			return fmt.Errorf("cannot get the token of the gh account %s: %w", user, err)
		}
	}
	// A block of the profile, even an empty one, hides the top-level block. The
	// error must not send the user to a token that is already there.
	file := `"token" in the "github" block of the config file`
	if ownBlock {
		file = `"token" in the "github" block of the profile, which is used in place of the top-level block`
	}
	why, fix := fmt.Sprintf("gh, which gave an error: %v", err), "fix gh"
	switch {
	case errors.Is(err, github.ErrNoGH):
		why, fix = "gh, which is not installed", `install gh and run "gh auth login"`
	case errors.Is(err, github.ErrNoGHLogin):
		why, fix = "gh, which is not logged in to github.com", `run "gh auth login"`
	}
	return fmt.Errorf(`no GitHub token found. Porthole looked in three places:
- the environment variables GH_TOKEN and GITHUB_TOKEN
- %s
- %s
Put a token in one of the first two, or %s`, file, why, fix)
}
