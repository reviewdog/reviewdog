package server

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/go-github/v94/github"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}
}

func generatePrivateKey(t *testing.T) (*rsa.PrivateKey, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key, pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})
}

func checkAppJWT(t *testing.T, key *rsa.PrivateKey, authorization string) {
	t.Helper()
	token, ok := strings.CutPrefix(authorization, "Bearer ")
	if !ok {
		t.Fatal("Authorization header is not a bearer token")
	}
	var claims jwt.RegisteredClaims
	if _, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) {
		return &key.PublicKey, nil
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuedAt()); err != nil {
		t.Fatalf("invalid JWT: %v", err)
	}
	if claims.Issuer != "14" {
		t.Errorf("issuer = %q, want 14", claims.Issuer)
	}
}

func TestNewGitHubClient_app(t *testing.T) {
	key, pemKey := generatePrivateKey(t)
	var redirected bool
	cli, err := NewGitHubClient(context.Background(), &NewGitHubClientOption{
		PrivateKey:    pemKey,
		IntegrationID: 14,
		Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "api.github.com" {
				redirected = true
				if r.Header.Get("Authorization") != "" {
					t.Error("credentials were sent to another host")
				}
				return jsonResponse(r, http.StatusOK, `{}`), nil
			}
			checkAppJWT(t, key, r.Header.Get("Authorization"))
			resp := jsonResponse(r, http.StatusFound, "")
			resp.Header.Set("Location", "https://other.example.com/")
			return resp, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := cli.Apps.Get(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if !redirected {
		t.Error("the redirect was not followed")
	}
}

func TestNewGitHubClient_invalidPrivateKey(t *testing.T) {
	if _, err := NewGitHubClient(context.Background(), &NewGitHubClientOption{PrivateKey: []byte("invalid")}); err == nil {
		t.Error("got no error, want error")
	}
}

func TestInstallationTokenSource(t *testing.T) {
	for _, tt := range []struct {
		name       string
		lifetime   time.Duration
		wantIssued int
	}{
		{name: "valid token is reused", lifetime: time.Hour, wantIssued: 1},
		{name: "expiring token is refreshed", lifetime: 5 * time.Second, wantIssued: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			key, pemKey := generatePrivateKey(t)
			issued := 0
			tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/app/installations/7/access_tokens" {
					checkAppJWT(t, key, r.Header.Get("Authorization"))
					issued++
					return jsonResponse(r, http.StatusCreated, fmt.Sprintf(`{"token":"token%d","expires_at":%q}`,
						issued, time.Now().Add(tt.lifetime).Format(time.RFC3339Nano))), nil
				}
				if got, want := r.Header.Get("Authorization"), fmt.Sprintf("Bearer token%d", issued); got != want {
					t.Errorf("Authorization = %q, want %q", got, want)
				}
				return jsonResponse(r, http.StatusOK, `{}`), nil
			})
			itr, err := ghinstallation.New(tr, 14, 7, pemKey)
			if err != nil {
				t.Fatal(err)
			}
			cli, err := github.NewClient(
				github.WithTransport(tr),
				github.WithTokenSource(&installationTokenSource{ctx: context.Background(), itr: itr}),
			)
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, _, err := cli.Repositories.Get(context.Background(), "o", "r"); err != nil {
					t.Fatal(err)
				}
			}
			if issued != tt.wantIssued {
				t.Errorf("issued %d tokens, want %d", issued, tt.wantIssued)
			}
		})
	}
}
