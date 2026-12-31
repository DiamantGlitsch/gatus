package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/TwiN/gatus/v5/config"
	"github.com/TwiN/gatus/v5/config/endpoint"
	"github.com/TwiN/gatus/v5/config/suite"
	"github.com/TwiN/gatus/v5/storage"
	"github.com/TwiN/gatus/v5/storage/store"
)

func TestSuiteStatusSummary(t *testing.T) {
	for _, typ := range []storage.Type{storage.TypeMemory, storage.TypeSQLite} {
		t.Run(string(typ), func(t *testing.T) {
			cfg := &storage.Config{Type: typ, MaximumNumberOfResults: 100, MaximumNumberOfEvents: 20}
			if typ == storage.TypeSQLite {
				cfg.Path = t.TempDir() + "/test.db"
			}
			if err := store.Initialize(cfg); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				store.Get().Close()
				if err := store.Initialize(nil); err != nil {
					t.Error(err)
				}
			})
			su := &suite.Suite{Name: "Checkout", Group: "Operations"}
			for i := range 2 {
				run := &suite.Result{
					Name: su.Name, Group: su.Group, Success: i == 0,
					Timestamp: time.Unix(int64(100+i), 0).UTC(), Duration: 10,
					Errors: []string{"run note"},
					EndpointResults: []*endpoint.Result{{
						Name: "step", Duration: 5, Success: i == 0,
						Timestamp: time.Unix(int64(100+i), 0).UTC(), Errors: []string{"step note"},
						ConditionResults: []*endpoint.ConditionResult{{Condition: "[STATUS] == 200", Success: i == 0}},
					}},
				}
				if err := store.Get().InsertSuiteResult(su, run); err != nil {
					t.Fatal(err)
				}
			}
			app := New(&config.Config{Storage: cfg, Suites: []*suite.Suite{su}}).Router()
			fetch := func(path string) []byte {
				t.Helper()
				resp, err := app.Test(httptest.NewRequest("GET", path, nil), -1)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				if err != nil || resp.StatusCode != 200 {
					t.Fatalf("%s: %d %v", path, resp.StatusCode, err)
				}
				return body
			}
			for _, page := range []string{"1", "2", "3"} {
				path := "/api/v1/suites/statuses?pageSize=1&page=" + page
				full := fetch(path)
				summary := fetch(path + "&view=summary")
				// Check the wire contract independently of the projection implementation.
				var got any
				if err := json.Unmarshal(summary, &got); err != nil {
					t.Fatal(err)
				}
				runs := []any{}
				if page != "3" {
					ok := page == "2"
					timestamp := "1970-01-01T00:01:41Z"
					if ok {
						timestamp = "1970-01-01T00:01:40Z"
					}
					runs = append(runs, map[string]any{"success": ok, "timestamp": timestamp, "duration": float64(10), "errors": []any{"run note"}, "endpointResults": []any{map[string]any{"name": "step", "success": ok, "duration": float64(5)}}})
					if !bytes.Contains(full, []byte("conditionResults")) {
						t.Fatalf("missing full condition details: %s", full)
					}
				}
				want := []any{map[string]any{"key": su.Key(), "name": su.Name, "group": su.Group, "results": runs}}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("page %s: got %s; want %#v", page, summary, want)
				}
				if !bytes.Equal(full, fetch(path)) {
					t.Fatal("summary request changed subsequent full response")
				}
			}
			detail := fetch("/api/v1/suites/" + su.Key() + "/statuses?view=summary")
			if !bytes.Contains(detail, []byte("conditionResults")) {
				t.Fatalf("detail changed: %s", detail)
			}
		})
	}
}
