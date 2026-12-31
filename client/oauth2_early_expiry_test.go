package client

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestOAuth2ConfigEarlyExpiry(t *testing.T) {
	for _, tc := range []struct {
		name           string
		expirySeconds  int
		earlyExpiry    string
		expectedCode   int
		expectedTokens int64
	}{
		{"default long token", 60, "", http.StatusUnauthorized, 1},
		{"explicit zero keeps default", 60, "0s", http.StatusUnauthorized, 1},
		{"default short token", 5, "", http.StatusOK, 2},
		{"custom early expiry", 60, "59.8s", http.StatusOK, 2},
		{"custom expiry margin not reached", 60, "30s", http.StatusUnauthorized, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tokens atomic.Int64
			var rejectFirst atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/token":
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"access_token":"local-token-%d","token_type":"Bearer","expires_in":%d}`, tokens.Add(1), tc.expirySeconds)
				case "/resource":
					auth := r.Header.Get("Authorization")
					if auth != fmt.Sprintf("Bearer local-token-%d", tokens.Load()) || (rejectFirst.Load() && auth == "Bearer local-token-1") {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					w.WriteHeader(http.StatusOK)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			configYAML := fmt.Sprintf("oauth2:\n  token-url: %s/token\n  client-id: dummy-client\n  client-secret: dummy-secret\n  scopes: [read]\n", server.URL)
			if tc.earlyExpiry != "" {
				configYAML += "  early-expiry: " + tc.earlyExpiry + "\n"
			}
			var cfg Config
			if err := yaml.Unmarshal([]byte(configYAML), &cfg); err != nil {
				t.Fatal(err)
			}
			if err := cfg.ValidateAndSetDefaults(); err != nil {
				t.Fatal(err)
			}
			httpClient := cfg.getHTTPClient()
			probe := func() int {
				t.Helper()
				resp, err := httpClient.Get(server.URL + "/resource")
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				return resp.StatusCode
			}
			if code := probe(); code != http.StatusOK {
				t.Fatalf("initial token check returned %d", code)
			}
			if tokens.Load() != 1 {
				t.Fatalf("expected one token request on initial probe, got %d", tokens.Load())
			}
			// Simulate a resource server refusing the first token earlier than the
			// expiration advertised by the token server. The larger configured
			// expiry buffer should request a replacement on the next health check.
			rejectFirst.Store(true)
			time.Sleep(300 * time.Millisecond)
			if tokens.Load() != 1 {
				t.Fatalf("expected no background token fetch, got %d requests", tokens.Load())
			}
			if code := probe(); code != tc.expectedCode {
				t.Errorf("second probe returned %d, want %d", code, tc.expectedCode)
			}
			if got := tokens.Load(); got != tc.expectedTokens {
				t.Errorf("expected %d token requests, got %d", tc.expectedTokens, got)
			}
		})
	}
}

func TestOAuth2ConfigRejectsNegativeEarlyExpiry(t *testing.T) {
	for _, earlyExpiry := range []time.Duration{-time.Second, 0, time.Minute} {
		cfg := &Config{OAuth2Config: &OAuth2Config{
			TokenURL: "http://127.0.0.1/token", ClientID: "dummy-client", ClientSecret: "dummy-secret", Scopes: []string{"read"}, EarlyExpiry: earlyExpiry,
		}}
		err := cfg.ValidateAndSetDefaults()
		if earlyExpiry < 0 {
			if !errors.Is(err, ErrInvalidClientOAuth2EarlyExpiry) {
				t.Fatalf("expected negative early-expiry to be rejected, got %v", err)
			}
		} else if err != nil {
			t.Fatalf("expected non-negative early-expiry to be accepted, got %v", err)
		}
	}
}
