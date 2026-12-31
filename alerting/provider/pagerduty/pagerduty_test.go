package pagerduty

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/TwiN/gatus/v5/alerting/alert"
	"github.com/TwiN/gatus/v5/client"
	"github.com/TwiN/gatus/v5/config/endpoint"
	"github.com/TwiN/gatus/v5/test"
)

func TestAlertProvider_Validate(t *testing.T) {
	invalidProvider := AlertProvider{DefaultConfig: Config{IntegrationKey: ""}}
	if err := invalidProvider.Validate(); err == nil {
		t.Error("provider shouldn't have been valid")
	}
	validProvider := AlertProvider{DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000000"}}
	if err := validProvider.Validate(); err != nil {
		t.Error("provider should've been valid")
	}
}

func TestAlertProvider_ValidateWithOverride(t *testing.T) {
	providerWithInvalidOverrideGroup := AlertProvider{
		DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000001"},
		Overrides: []Override{
			{
				Config: Config{IntegrationKey: "00000000000000000000000000000002"},
				Group:  "",
			},
		},
	}
	if err := providerWithInvalidOverrideGroup.Validate(); err == nil {
		t.Error("provider Group shouldn't have been valid")
	}
	providerWithValidOverride := AlertProvider{
		DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000001"},
		Overrides: []Override{
			{
				Config: Config{IntegrationKey: "00000000000000000000000000000002"},
				Group:  "group",
			},
		},
	}
	if err := providerWithValidOverride.Validate(); err != nil {
		t.Error("provider should've been valid, got error:", err.Error())
	}
}

func TestAlertProvider_Send(t *testing.T) {
	defer client.InjectHTTPClient(nil)
	firstDescription := "description-1"
	secondDescription := "description-2"
	scenarios := []struct {
		Name             string
		Provider         AlertProvider
		Alert            alert.Alert
		Resolved         bool
		MockRoundTripper test.MockRoundTripper
		ExpectedError    bool
	}{
		{
			Name:     "triggered",
			Provider: AlertProvider{DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000000"}},
			Alert:    alert.Alert{Description: &firstDescription, SuccessThreshold: 5, FailureThreshold: 3},
			Resolved: false,
			MockRoundTripper: test.MockRoundTripper(func(r *http.Request) *http.Response {
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}
			}),
			ExpectedError: false,
		},
		{
			Name:     "triggered-error",
			Provider: AlertProvider{DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000000"}},
			Alert:    alert.Alert{Description: &firstDescription, SuccessThreshold: 5, FailureThreshold: 3},
			Resolved: false,
			MockRoundTripper: test.MockRoundTripper(func(r *http.Request) *http.Response {
				return &http.Response{StatusCode: http.StatusInternalServerError, Body: http.NoBody}
			}),
			ExpectedError: true,
		},
		{
			Name:     "resolved",
			Provider: AlertProvider{DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000000"}},
			Alert:    alert.Alert{Description: &secondDescription, SuccessThreshold: 5, FailureThreshold: 3},
			Resolved: true,
			MockRoundTripper: test.MockRoundTripper(func(r *http.Request) *http.Response {
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}
			}),
			ExpectedError: false,
		},
		{
			Name:     "resolved-error",
			Provider: AlertProvider{DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000000"}},
			Alert:    alert.Alert{Description: &secondDescription, SuccessThreshold: 5, FailureThreshold: 3},
			Resolved: true,
			MockRoundTripper: test.MockRoundTripper(func(r *http.Request) *http.Response {
				return &http.Response{StatusCode: http.StatusInternalServerError, Body: http.NoBody}
			}),
			ExpectedError: true,
		},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			client.InjectHTTPClient(&http.Client{Transport: scenario.MockRoundTripper})
			err := scenario.Provider.Send(
				&endpoint.Endpoint{Name: "endpoint-name"},
				&scenario.Alert,
				&endpoint.Result{
					ConditionResults: []*endpoint.ConditionResult{
						{Condition: "[CONNECTED] == true", Success: scenario.Resolved},
						{Condition: "[STATUS] == 200", Success: scenario.Resolved},
					},
				},
				scenario.Resolved,
			)
			if scenario.ExpectedError && err == nil {
				t.Error("expected error, got none")
			}
			if !scenario.ExpectedError && err != nil {
				t.Error("expected no error, got", err.Error())
			}
		})
	}
}

func TestAlertProvider_SendReminderKeepsIncidentKey(t *testing.T) {
	defer client.InjectHTTPClient(nil)
	provider := AlertProvider{DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000000"}}
	sendOnResolved := true
	a := alert.Alert{SendOnResolved: &sendOnResolved}
	ep := &endpoint.Endpoint{Name: "test-endpoint"}
	openAlerts := map[string]bool{}
	generatedKeys := 0
	client.InjectHTTPClient(&http.Client{Transport: test.MockRoundTripper(func(r *http.Request) *http.Response {
		var body Body
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		key := body.DedupKey
		switch body.EventAction {
		case "trigger":
			// Simulate the Events API: each trigger without a key creates a new alert.
			if key == "" {
				generatedKeys++
				key = fmt.Sprintf("incident-%d", generatedKeys)
			}
			openAlerts[key] = true
		case "resolve":
			if !openAlerts[key] {
				t.Errorf("unexpected resolve key %q", key)
			}
			delete(openAlerts, key)
		default:
			t.Fatalf("unexpected event action %q", body.EventAction)
		}
		return &http.Response{StatusCode: http.StatusAccepted, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"status":"success","dedup_key":%q}`, key)))}
	})})

	for cycle := 0; cycle < 2; cycle++ {
		if err := provider.Send(ep, &a, &endpoint.Result{}, false); err != nil {
			t.Fatal(err)
		}
		initialKey := a.ResolveKey
		a.Triggered = true // The watchdog marks the alert triggered after successful Send.
		for i := 0; i < 2; i++ {
			if err := provider.Send(ep, &a, &endpoint.Result{}, false); err != nil {
				t.Fatal(err)
			}
			if a.ResolveKey != initialKey {
				t.Errorf("reminder replaced original deduplication key %q with %q", initialKey, a.ResolveKey)
			}
		}
		a.Triggered = false // The watchdog clears Triggered before sending recovery.
		if err := provider.Send(ep, &a, &endpoint.Result{Success: true}, true); err != nil {
			t.Fatal(err)
		}
		if len(openAlerts) > 0 {
			t.Errorf("recovery left %d alert(s) open", len(openAlerts))
		}
		if a.ResolveKey != "" {
			t.Errorf("recovery did not clear deduplication key %q", a.ResolveKey)
		}
	}
	if generatedKeys != 2 {
		t.Errorf("expected one new alert per incident cycle, got %d", generatedKeys)
	}
}

func TestAlertProvider_SendHandlesMissingDedupKey(t *testing.T) {
	defer client.InjectHTTPClient(nil)
	provider := AlertProvider{DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000000"}}
	ep := &endpoint.Endpoint{Name: "test-endpoint"}
	sendOnResolved := true
	for _, tc := range []struct {
		name            string
		triggered       bool
		response        string
		expectedRequest string
		expectedKey     string
	}{
		{"reminder response omits key", true, `{"status":"success"}`, "known-key", "known-key"},
		{"reminder response cannot be decoded", true, `{`, "known-key", "known-key"},
		{"new incident response omits key", false, `{"status":"success"}`, "", ""},
		{"new incident response cannot be decoded", false, `{`, "", ""},
		{"new incident response returns new key", false, `{"status":"success","dedup_key":"new-key"}`, "", "new-key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client.InjectHTTPClient(&http.Client{Transport: test.MockRoundTripper(func(r *http.Request) *http.Response {
				var body Body
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if body.DedupKey != tc.expectedRequest {
					t.Errorf("expected request deduplication key %q, got %q", tc.expectedRequest, body.DedupKey)
				}
				return &http.Response{StatusCode: http.StatusAccepted, Body: io.NopCloser(strings.NewReader(tc.response))}
			})})
			a := alert.Alert{SendOnResolved: &sendOnResolved, Triggered: tc.triggered, ResolveKey: "known-key"}
			if err := provider.Send(ep, &a, &endpoint.Result{}, false); err != nil {
				t.Fatal(err)
			}
			if a.ResolveKey != tc.expectedKey {
				t.Errorf("expected retained deduplication key %q, got %q", tc.expectedKey, a.ResolveKey)
			}
		})
	}
}

func TestAlertProvider_buildRequestBody(t *testing.T) {
	description := "test"
	scenarios := []struct {
		Name         string
		Provider     AlertProvider
		Alert        alert.Alert
		Resolved     bool
		ExpectedBody string
	}{
		{
			Name:         "triggered",
			Provider:     AlertProvider{DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000000"}},
			Alert:        alert.Alert{Description: &description},
			Resolved:     false,
			ExpectedBody: "{\"routing_key\":\"00000000000000000000000000000000\",\"dedup_key\":\"\",\"event_action\":\"trigger\",\"payload\":{\"summary\":\"TRIGGERED: endpoint-name - test\",\"source\":\"Gatus\",\"severity\":\"critical\"}}",
		},
		{
			Name:         "reminder-without-send-on-resolved",
			Provider:     AlertProvider{DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000000"}},
			Alert:        alert.Alert{Description: &description, Triggered: true, ResolveKey: "old-key"},
			Resolved:     false,
			ExpectedBody: `{"routing_key":"00000000000000000000000000000000","dedup_key":"","event_action":"trigger","payload":{"summary":"TRIGGERED: endpoint-name - test","source":"Gatus","severity":"critical"}}`,
		},
		{
			Name:         "resolved",
			Provider:     AlertProvider{DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000000"}},
			Alert:        alert.Alert{Description: &description, ResolveKey: "key"},
			Resolved:     true,
			ExpectedBody: "{\"routing_key\":\"00000000000000000000000000000000\",\"dedup_key\":\"key\",\"event_action\":\"resolve\",\"payload\":{\"summary\":\"RESOLVED: endpoint-name - test\",\"source\":\"Gatus\",\"severity\":\"critical\"}}",
		},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			body := scenario.Provider.buildRequestBody(&scenario.Provider.DefaultConfig, &endpoint.Endpoint{Name: "endpoint-name"}, &scenario.Alert, &endpoint.Result{}, scenario.Resolved)
			if string(body) != scenario.ExpectedBody {
				t.Errorf("expected:\n%s\ngot:\n%s", scenario.ExpectedBody, body)
			}
			out := make(map[string]interface{})
			if err := json.Unmarshal(body, &out); err != nil {
				t.Error("expected body to be valid JSON, got error:", err.Error())
			}
		})
	}
}

func TestAlertProvider_GetDefaultAlert(t *testing.T) {
	if (&AlertProvider{DefaultAlert: &alert.Alert{}}).GetDefaultAlert() == nil {
		t.Error("expected default alert to be not nil")
	}
	if (&AlertProvider{DefaultAlert: nil}).GetDefaultAlert() != nil {
		t.Error("expected default alert to be nil")
	}
}

func TestAlertProvider_GetConfig(t *testing.T) {
	scenarios := []struct {
		Name           string
		Provider       AlertProvider
		InputGroup     string
		InputAlert     alert.Alert
		ExpectedOutput Config
	}{
		{
			Name: "provider-no-override-specify-no-group-should-default",
			Provider: AlertProvider{
				DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000001"},
				Overrides:     nil,
			},
			InputGroup:     "",
			InputAlert:     alert.Alert{},
			ExpectedOutput: Config{IntegrationKey: "00000000000000000000000000000001"},
		},
		{
			Name: "provider-no-override-specify-group-should-default",
			Provider: AlertProvider{
				DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000001"},
				Overrides:     nil,
			},
			InputGroup:     "group",
			InputAlert:     alert.Alert{},
			ExpectedOutput: Config{IntegrationKey: "00000000000000000000000000000001"},
		},
		{
			Name: "provider-with-override-specify-no-group-should-default",
			Provider: AlertProvider{
				DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000001"},
				Overrides: []Override{
					{
						Group:  "group",
						Config: Config{IntegrationKey: "00000000000000000000000000000002"},
					},
				},
			},
			InputGroup:     "",
			InputAlert:     alert.Alert{},
			ExpectedOutput: Config{IntegrationKey: "00000000000000000000000000000001"},
		},
		{
			Name: "provider-with-override-specify-group-should-override",
			Provider: AlertProvider{
				DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000001"},
				Overrides: []Override{
					{
						Group:  "group",
						Config: Config{IntegrationKey: "00000000000000000000000000000002"},
					},
				},
			},
			InputGroup:     "group",
			InputAlert:     alert.Alert{},
			ExpectedOutput: Config{IntegrationKey: "00000000000000000000000000000002"},
		},
		{
			Name: "provider-with-group-override-and-alert-override--alert-override-should-take-precedence",
			Provider: AlertProvider{
				DefaultConfig: Config{IntegrationKey: "00000000000000000000000000000001"},
				Overrides: []Override{
					{
						Group:  "group",
						Config: Config{IntegrationKey: "00000000000000000000000000000002"},
					},
				},
			},
			InputGroup:     "group",
			InputAlert:     alert.Alert{ProviderOverride: map[string]any{"integration-key": "00000000000000000000000000000003"}},
			ExpectedOutput: Config{IntegrationKey: "00000000000000000000000000000003"},
		},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			got, err := scenario.Provider.GetConfig(scenario.InputGroup, &scenario.InputAlert)
			if err != nil {
				t.Fatalf("unexpected error: %s", err)
			}
			if got.IntegrationKey != scenario.ExpectedOutput.IntegrationKey {
				t.Errorf("expected %s, got %s", scenario.ExpectedOutput.IntegrationKey, got.IntegrationKey)
			}
			// Test ValidateOverrides as well, since it really just calls GetConfig
			if err = scenario.Provider.ValidateOverrides(scenario.InputGroup, &scenario.InputAlert); err != nil {
				t.Errorf("unexpected error: %s", err)
			}
		})
	}
}
