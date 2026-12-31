package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TwiN/gatus/v5/client"
	"github.com/TwiN/gatus/v5/config"
	"github.com/TwiN/gatus/v5/config/endpoint"
	"github.com/TwiN/gatus/v5/config/remote"
	"github.com/TwiN/gatus/v5/storage"
	"github.com/TwiN/gatus/v5/storage/store"
	"github.com/gofiber/fiber/v2"
)

// endpointStatusBlockingTransport is an in-process fake: it never opens a remote
// connection. Holding the response open ensures several requests see a cold cache.
type endpointStatusBlockingTransport struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func (rt *endpointStatusBlockingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.calls.Add(1)
	rt.started <- struct{}{}
	select {
	case <-rt.release:
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`[{"name":"remote","key":"remote","results":[]}]`)), Header: make(http.Header)}, nil
	case <-req.Context().Done():
		return nil, req.Context().Err()
	}
}

func TestEndpointStatusesCoalescesConcurrentCacheMisses(t *testing.T) {
	// Use the application's real handler and a loopback connection so one
	// client can disconnect without interrupting the shared cache fill.
	if err := store.Initialize(nil); err != nil {
		t.Fatal(err)
	}
	cache.Clear()
	t.Cleanup(func() {
		store.Get().Close()
		_ = store.Initialize(nil)
		cache.Clear()
	})
	ep := &endpoint.Endpoint{Name: "test", Group: "local"}
	start := time.Now()
	for i := 1; i <= 2; i++ {
		if err := store.Get().InsertEndpointResult(ep, &endpoint.Result{Success: true, Timestamp: start.Add(time.Duration(i) * time.Second), Duration: time.Duration(i) * time.Millisecond}); err != nil {
			t.Fatal(err)
		}
	}
	transport := &endpointStatusBlockingTransport{started: make(chan struct{}, 10), release: make(chan struct{})}
	client.InjectHTTPClient(&http.Client{Transport: transport, Timeout: 5 * time.Second})
	t.Cleanup(func() { client.InjectHTTPClient(nil) })
	cfg := &config.Config{
		Storage: &storage.Config{MaximumNumberOfResults: 100},
		Remote:  &remote.Config{Instances: []remote.Instance{{URL: "http://remote.invalid/statuses"}}},
	}
	app := fiber.New(fiber.Config{DisableStartupMessage: true, Immutable: true})
	entered := make(chan struct{}, 10)
	app.Use(func(c *fiber.Ctx) error { entered <- struct{}{}; return c.Next() })
	app.Get("/statuses", EndpointStatuses(cfg))
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serverDone := make(chan error, 1)
	go func() { serverDone <- app.Listener(listener) }()
	t.Cleanup(func() {
		_ = app.Shutdown()
		_ = listener.Close()
		select {
		case <-serverDone:
		case <-time.After(5 * time.Second):
			t.Error("listener did not shut down")
		}
	})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(transport.release) }) }
	t.Cleanup(release)
	url := "http://" + listener.Addr().String() + "/statuses?"
	httpClient := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: 5 * time.Second}
	type outcome struct {
		statuses []*endpoint.Status
		err      error
	}
	request := func(ctx context.Context, query string) <-chan outcome {
		result := make(chan outcome, 1)
		go func() {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+query, nil)
			if err != nil {
				result <- outcome{err: err}
				return
			}
			res, err := httpClient.Do(req)
			if err != nil {
				result <- outcome{err: err}
				return
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				result <- outcome{err: errors.New(res.Status)}
				return
			}
			var statuses []*endpoint.Status
			err = json.NewDecoder(res.Body).Decode(&statuses)
			result <- outcome{statuses: statuses, err: err}
		}()
		return result
	}
	wait := func(ch <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s", what)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	leader := request(ctx, "page=1&pageSize=1")
	wait(entered, "first handler")
	wait(transport.started, "first remote lookup")
	var followers []<-chan outcome
	for i := 0; i < 4; i++ {
		followers = append(followers, request(context.Background(), "page=1&pageSize=1"))
	}
	for range followers {
		wait(entered, "same-page handler")
	}
	// A different page must not join the first page's ongoing cache fill.
	otherPage := request(context.Background(), "page=2&pageSize=1")
	wait(entered, "different-page handler")
	wait(transport.started, "different-page remote lookup")
	otherSize := request(context.Background(), "page=1&pageSize=2")
	wait(entered, "different-page-size handler")
	wait(transport.started, "different-page-size remote lookup")
	cancel()
	if out := <-leader; !errors.Is(out.err, context.Canceled) {
		t.Fatalf("expected the leading client to disconnect, got %v", out.err)
	}
	release()
	assert := func(ch <-chan outcome, want ...time.Duration) {
		t.Helper()
		out := <-ch
		if out.err != nil || len(out.statuses) != 2 || out.statuses[0].Key != ep.Key() || out.statuses[1].Name != "remote" || len(out.statuses[0].Results) != len(want) {
			t.Fatalf("unexpected page response: %+v (err %v)", out.statuses, out.err)
		}
		for i, duration := range want {
			if out.statuses[0].Results[i].Duration != duration {
				t.Errorf("unexpected result %d duration %s (wanted %s)", i, out.statuses[0].Results[i].Duration, duration)
			}
		}
	}
	for _, follower := range followers {
		assert(follower, 2*time.Millisecond)
	}
	assert(otherPage, time.Millisecond)
	assert(otherSize, time.Millisecond, 2*time.Millisecond)
	assert(request(context.Background(), "page=1&pageSize=1"), 2*time.Millisecond)
	if got := transport.calls.Load(); got != 3 {
		t.Errorf("expected one remote lookup for each unique page and page size, got %d", got)
	}
}

func TestEndpointStatusesRetriesFailedCacheFill(t *testing.T) {
	cfg := &config.Config{Storage: &storage.Config{Type: storage.TypeSQLite, Path: t.TempDir() + "/retry.db", MaximumNumberOfResults: storage.DefaultMaximumNumberOfResults, MaximumNumberOfEvents: storage.DefaultMaximumNumberOfEvents}}
	if err := store.Initialize(cfg.Storage); err != nil {
		t.Fatal(err)
	}
	cache.Clear()
	t.Cleanup(func() { store.Get().Close(); _ = store.Initialize(nil); cache.Clear() })
	app := fiber.New()
	app.Get("/statuses", EndpointStatuses(cfg))
	store.Get().Close()
	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/statuses?page=1&pageSize=50", nil))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("expected failed storage read status 500, got %d", res.StatusCode)
	}
	if err := store.Initialize(nil); err != nil {
		t.Fatal(err)
	}
	if err := store.Get().InsertEndpointResult(&endpoint.Endpoint{Name: "test"}, &endpoint.Result{Success: true, Timestamp: time.Now()}); err != nil {
		t.Fatal(err)
	}
	res, err = app.Test(httptest.NewRequest(http.MethodGet, "/statuses?page=1&pageSize=50", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected recovery status 200, got %d", res.StatusCode)
	}
	var statuses []*endpoint.Status
	if err := json.NewDecoder(res.Body).Decode(&statuses); err != nil || len(statuses) != 1 || len(statuses[0].Results) != 1 {
		t.Fatalf("unexpected recovered status: %+v, %v", statuses, err)
	}
}
