package client

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

func TestDefaultHTTPClientConcurrent(t *testing.T) {
	const goroutines = 16
	var clients [goroutines]*http.Client
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			clients[i] = GetHTTPClient(nil)
		}()
	}
	close(start)
	wg.Wait()
	for _, c := range clients {
		if c == nil || c != clients[0] {
			t.Fatal("concurrent default client requests did not return one shared client")
		}
	}
}

func TestDefaultHTTPClientConfigIsolation(t *testing.T) {
	shared := GetHTTPClient(nil)
	cfg := GetDefaultConfig()
	cfg.Timeout = time.Second
	cfg.Insecure = true
	cfg.IgnoreRedirect = true
	cfg.StoreCookies = true
	configured := GetHTTPClient(cfg)
	if configured == shared {
		t.Error("default config copy unexpectedly reused the shared HTTP client")
	}
	if configured.Timeout != time.Second || !configured.Transport.(*http.Transport).TLSClientConfig.InsecureSkipVerify || configured.Jar == nil {
		t.Errorf("client configuration was ignored: timeout=%s, insecure=%t, cookie jar=%t", configured.Timeout,
			configured.Transport.(*http.Transport).TLSClientConfig.InsecureSkipVerify, configured.Jar != nil)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.SetCookie(w, &http.Cookie{Name: "test", Value: "value", Path: "/"})
			http.Redirect(w, r, "/ok", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	checkResponse := func(c *http.Client, status int) {
		t.Helper()
		response, err := c.Get(server.URL + "/redirect")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != status {
			t.Errorf("expected response status %d, got %d", status, response.StatusCode)
		}
	}
	checkResponse(configured, http.StatusFound)
	checkResponse(shared, http.StatusOK)
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if configured.Jar != nil {
		cookies := configured.Jar.Cookies(u)
		if len(cookies) != 1 || cookies[0].Name != "test" {
			t.Errorf("configured client did not retain the response cookie: %v", cookies)
		}
	}
	if shared.Timeout != defaultTimeout || shared.Jar != nil || shared.Transport.(*http.Transport).TLSClientConfig.InsecureSkipVerify {
		t.Fatal("configured client changed shared defaults")
	}
	if GetHTTPClient(cfg) != configured || GetHTTPClient(nil) != shared {
		t.Fatal("client reuse within each configuration changed")
	}
}

func TestDefaultHTTPClientPreservesInjection(t *testing.T) {
	defer InjectHTTPClient(nil)
	shared := GetHTTPClient(nil)
	cfg := GetDefaultConfig()
	configured := GetHTTPClient(cfg)
	mock := &http.Client{Timeout: 7 * time.Second}
	InjectHTTPClient(mock)
	if GetHTTPClient(nil) != mock || GetHTTPClient(cfg) != mock {
		t.Fatal("injected client did not take precedence")
	}
	InjectHTTPClient(nil)
	if GetHTTPClient(nil) != shared || GetHTTPClient(cfg) != configured {
		t.Fatal("removing the injection did not restore the cached clients")
	}
}
