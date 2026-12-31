package api

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/TwiN/gatus/v5/config"
	"github.com/TwiN/gatus/v5/config/endpoint"
	"github.com/TwiN/gatus/v5/storage/store"
	"github.com/TwiN/gatus/v5/watchdog"
	"github.com/wcharczuk/go-chart/v2"
)

func TestResponseTimeChart(t *testing.T) {
	defer store.Get().Clear()
	defer cache.Clear()
	cfg := &config.Config{
		Metrics: true,
		Endpoints: []*endpoint.Endpoint{
			{
				Name:  "frontend",
				Group: "core",
			},
			{
				Name:  "backend",
				Group: "core",
			},
		},
	}
	watchdog.UpdateEndpointStatus(cfg.Endpoints[0], &endpoint.Result{Success: true, Duration: time.Millisecond, Timestamp: time.Now()})
	watchdog.UpdateEndpointStatus(cfg.Endpoints[1], &endpoint.Result{Success: false, Duration: time.Second, Timestamp: time.Now()})
	api := New(cfg)
	router := api.Router()
	type Scenario struct {
		Name         string
		Path         string
		ExpectedCode int
		Gzip         bool
	}
	scenarios := []Scenario{
		{
			Name:         "chart-response-time-24h",
			Path:         "/api/v1/endpoints/core_backend/response-times/24h/chart.svg",
			ExpectedCode: http.StatusOK,
		},
		{
			Name:         "chart-response-time-7d",
			Path:         "/api/v1/endpoints/core_frontend/response-times/7d/chart.svg",
			ExpectedCode: http.StatusOK,
		},
		{
			Name:         "chart-response-time-30d",
			Path:         "/api/v1/endpoints/core_frontend/response-times/30d/chart.svg",
			ExpectedCode: http.StatusOK,
		},
		{
			Name:         "chart-response-time-with-invalid-duration",
			Path:         "/api/v1/endpoints/core_backend/response-times/3d/chart.svg",
			ExpectedCode: http.StatusBadRequest,
		},
		{
			Name:         "chart-response-time-for-invalid-key",
			Path:         "/api/v1/endpoints/invalid_key/response-times/7d/chart.svg",
			ExpectedCode: http.StatusNotFound,
		},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			request := httptest.NewRequest("GET", scenario.Path, http.NoBody)
			if scenario.Gzip {
				request.Header.Set("Accept-Encoding", "gzip")
			}
			response, err := router.Test(request)
			if err != nil {
				return
			}
			if response.StatusCode != scenario.ExpectedCode {
				t.Errorf("%s %s should have returned %d, but returned %d instead", request.Method, request.URL, scenario.ExpectedCode, response.StatusCode)
			}
		})
	}
}

func TestResponseTimeChartTimezone(t *testing.T) {
	defer store.Get().Clear()
	defer cache.Clear()
	ep := &endpoint.Endpoint{Name: "chart-timezone"}
	at := time.Now().Truncate(time.Hour).Add(-2 * time.Hour)
	watchdog.UpdateEndpointStatus(ep, &endpoint.Result{Success: true, Duration: time.Millisecond, Timestamp: at})
	router := New(&config.Config{Endpoints: []*endpoint.Endpoint{ep}}).Router()
	for _, tc := range []struct {
		query string
		want  time.Time
	}{
		{"", at.Local()},
		{"?tz=Not/AZone", at.Local()},
		{"?tz=UTC", at.UTC()},
		{"?tz=Asia%2FKathmandu", at.In(time.FixedZone("NPT", 5*3600+45*60))},
	} {
		t.Run(tc.query, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/api/v1/endpoints/"+ep.Key()+"/response-times/24h/chart.svg"+tc.query, http.NoBody)
			response, err := router.Test(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("unexpected status: %d", response.StatusCode)
			}
			var svg struct {
				Labels []string `xml:"text"`
			}
			if err := xml.NewDecoder(response.Body).Decode(&svg); err != nil {
				t.Fatal(err)
			}
			var lastTimeLabel string
			for _, label := range svg.Labels {
				if _, err := time.Parse(timeFormat, label); err == nil {
					lastTimeLabel = label
				}
			}
			if want := tc.want.Format(timeFormat); lastTimeLabel != want {
				t.Errorf("last SVG time label = %q; want %q", lastTimeLabel, want)
			}
		})
	}
}

func TestChartTimeFormatterInZone(t *testing.T) {
	// In New York, March 8, 2026 jumps from 01:59 EST to 03:00 EDT.
	zone := "America/New_York"
	formatTime := chartTimeFormatterInZone(chart.TimeValueFormatterWithFormat(timeFormat), zone)
	at := time.Date(2026, 3, 8, 6, 30, 0, 0, time.UTC)
	if got := formatTime(chart.TimeToFloat64(at)); got != "1:30AM" {
		t.Errorf("before DST transition: got %q; want 1:30AM", got)
	}
	if got := formatTime(chart.TimeToFloat64(at.Add(time.Hour))); got != "3:30AM" {
		t.Errorf("after DST transition: got %q; want 3:30AM", got)
	}
	formatDate := chartTimeFormatterInZone(chart.TimeDateValueFormatter, zone)
	if got := formatDate(chart.TimeToFloat64(at.Add(-3 * time.Hour))); got != "2026-03-07" {
		t.Errorf("previous local date: got %q; want 2026-03-07", got)
	}
}

func TestResponseTimeHistory(t *testing.T) {
	defer store.Get().Clear()
	defer cache.Clear()
	cfg := &config.Config{
		Metrics: true,
		Endpoints: []*endpoint.Endpoint{
			{
				Name:  "frontend",
				Group: "core",
			},
			{
				Name:  "backend",
				Group: "core",
			},
		},
	}
	watchdog.UpdateEndpointStatus(cfg.Endpoints[0], &endpoint.Result{Success: true, Duration: time.Millisecond, Timestamp: time.Now()})
	watchdog.UpdateEndpointStatus(cfg.Endpoints[1], &endpoint.Result{Success: false, Duration: time.Second, Timestamp: time.Now()})
	api := New(cfg)
	router := api.Router()
	type Scenario struct {
		Name         string
		Path         string
		ExpectedCode int
	}
	scenarios := []Scenario{
		{
			Name:         "history-response-time-24h",
			Path:         "/api/v1/endpoints/core_backend/response-times/24h/history",
			ExpectedCode: http.StatusOK,
		},
		{
			Name:         "history-response-time-7d",
			Path:         "/api/v1/endpoints/core_frontend/response-times/7d/history",
			ExpectedCode: http.StatusOK,
		},
		{
			Name:         "history-response-time-30d",
			Path:         "/api/v1/endpoints/core_frontend/response-times/30d/history",
			ExpectedCode: http.StatusOK,
		},
		{
			Name:         "history-response-time-with-invalid-duration",
			Path:         "/api/v1/endpoints/core_backend/response-times/3d/history",
			ExpectedCode: http.StatusBadRequest,
		},
		{
			Name:         "history-response-time-for-invalid-key",
			Path:         "/api/v1/endpoints/invalid_key/response-times/7d/history",
			ExpectedCode: http.StatusNotFound,
		},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			request := httptest.NewRequest("GET", scenario.Path, http.NoBody)
			response, err := router.Test(request)
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != scenario.ExpectedCode {
				t.Errorf("%s %s should have returned %d, but returned %d instead", request.Method, request.URL, scenario.ExpectedCode, response.StatusCode)
			}
		})
	}
}
