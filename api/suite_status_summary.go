package api

import (
	"time"

	"github.com/TwiN/gatus/v5/config/suite"
)

// The dashboard shows history and a per-step tooltip. The detail page uses
// the full status endpoint when an operator wants individual condition results.
type suiteSummary struct {
	Key     string            `json:"key"`
	Name    string            `json:"name,omitempty"`
	Group   string            `json:"group,omitempty"`
	Results []suiteRunSummary `json:"results"`
}

type suiteRunSummary struct {
	Success         bool               `json:"success"`
	Timestamp       time.Time          `json:"timestamp"`
	Duration        time.Duration      `json:"duration"`
	Errors          []string           `json:"errors,omitempty"`
	EndpointResults []suiteStepSummary `json:"endpointResults"`
}

type suiteStepSummary struct {
	Name     string        `json:"name,omitempty"`
	Success  bool          `json:"success"`
	Duration time.Duration `json:"duration"`
}

func summarizeSuites(statuses []*suite.Status) []suiteSummary {
	summaries := make([]suiteSummary, 0, len(statuses))
	for _, status := range statuses {
		s := suiteSummary{
			Key: status.Key, Name: status.Name, Group: status.Group,
			Results: make([]suiteRunSummary, 0, len(status.Results)),
		}
		for _, run := range status.Results {
			r := suiteRunSummary{
				Success: run.Success, Duration: run.Duration, Timestamp: run.Timestamp,
				Errors: run.Errors, EndpointResults: make([]suiteStepSummary, 0, len(run.EndpointResults)),
			}
			for _, step := range run.EndpointResults {
				r.EndpointResults = append(r.EndpointResults, suiteStepSummary{Name: step.Name, Success: step.Success, Duration: step.Duration})
			}
			s.Results = append(s.Results, r)
		}
		summaries = append(summaries, s)
	}
	return summaries
}
