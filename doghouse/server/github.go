package server

import (
	"context"
	"crypto/rsa"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/go-github/v94/github"
	"golang.org/x/oauth2"
)

type NewGitHubClientOption struct {
	// Required
	PrivateKey []byte
	// Required
	IntegrationID int

	// RepoOwner is required for installation API.
	RepoOwner string

	// Optional
	Client *http.Client
}

// NewGitHubClient returns a client authenticated as the installation for
// opt.RepoOwner, or as the GitHub App itself if RepoOwner is empty.
// ctx is also used to refresh installation tokens, so it must outlive the client.
func NewGitHubClient(ctx context.Context, opt *NewGitHubClientOption) (*github.Client, error) {
	client := opt.Client
	if client == nil {
		client = http.DefaultClient
	}

	ts, err := githubAppTokenSource(ctx, client, opt)
	if err != nil {
		return nil, fmt.Errorf("failed to create gh token source: %w", err)
	}

	return github.NewClient(
		github.WithTransport(getTransport(client)),
		github.WithTimeout(client.Timeout),
		github.WithTokenSource(ts),
	)
}

func githubAppTokenSource(ctx context.Context, client *http.Client, opt *NewGitHubClientOption) (oauth2.TokenSource, error) {
	if opt.RepoOwner == "" {
		return newAppTokenSource(int64(opt.IntegrationID), opt.PrivateKey)
	}
	installationID, err := findInstallationID(ctx, opt)
	if err != nil {
		return nil, err
	}
	itr, err := ghinstallation.New(getTransport(client), int64(opt.IntegrationID), installationID, opt.PrivateKey)
	if err != nil {
		return nil, err
	}
	return &installationTokenSource{ctx: ctx, itr: itr}, nil
}

// appTokenSource issues JWTs that authenticate as the GitHub App itself.
type appTokenSource struct {
	appID int64
	key   *rsa.PrivateKey
}

func newAppTokenSource(appID int64, privateKey []byte) (*appTokenSource, error) {
	key, err := jwt.ParseRSAPrivateKeyFromPEM(privateKey)
	if err != nil {
		return nil, fmt.Errorf("could not parse private key: %w", err)
	}
	return &appTokenSource{appID: appID, key: key}, nil
}

func (s *appTokenSource) Token() (*oauth2.Token, error) {
	// Backdate the issue time to allow for clock drift.
	iat := time.Now().Add(-30 * time.Second).Truncate(time.Second)
	exp := iat.Add(2 * time.Minute)
	signed, err := jwt.NewWithClaims(jwt.SigningMethodRS256, &jwt.RegisteredClaims{
		IssuedAt:  jwt.NewNumericDate(iat),
		ExpiresAt: jwt.NewNumericDate(exp),
		Issuer:    strconv.FormatInt(s.appID, 10),
	}).SignedString(s.key)
	if err != nil {
		return nil, fmt.Errorf("could not sign jwt: %w", err)
	}
	return &oauth2.Token{AccessToken: signed, Expiry: exp}, nil
}

// installationTokenSource issues installation access tokens.
type installationTokenSource struct {
	ctx context.Context // oauth2.TokenSource does not accept a context.
	itr *ghinstallation.Transport
}

func (s *installationTokenSource) Token() (*oauth2.Token, error) {
	token, err := s.itr.Token(s.ctx)
	if err != nil {
		return nil, err
	}
	// Without Expiry, the token would be cached forever.
	expiresAt, _, err := s.itr.Expiry()
	if err != nil {
		return nil, err
	}
	return &oauth2.Token{AccessToken: token, Expiry: expiresAt}, nil
}

func getTransport(client *http.Client) http.RoundTripper {
	if client.Transport != nil {
		return client.Transport
	}
	return http.DefaultTransport
}

func findInstallationID(ctx context.Context, opt *NewGitHubClientOption) (int64, error) {
	appCli, err := NewGitHubClient(ctx, &NewGitHubClientOption{
		PrivateKey:    opt.PrivateKey,
		IntegrationID: opt.IntegrationID,
		Client:        &http.Client{}, // Use different client to get installation.
		// Do no set RepoOwner.
	})
	if err != nil {
		return 0, err
	}
	inst, _, err := appCli.Apps.GetUserInstallation(ctx, opt.RepoOwner)
	if err != nil {
		return 0, err
	}
	return inst.GetID(), nil
}
