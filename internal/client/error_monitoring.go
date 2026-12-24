package client

import (
	"context"
	"sync"
)

// Error monitoring captures the errors an environment's application reports.
// It is available only for some frameworks. Every change takes effect on the
// environment's next deployment.

// EnvironmentErrorMonitoring is the error_monitoring object of an environment
// response. The redaction lists include the entries Laravel Cloud always
// redacts, and nothing tells those apart from the ones that were added.
type EnvironmentErrorMonitoring struct {
	Enabled                    bool     `json:"enabled"`
	CaptureRequestPayload      bool     `json:"capture_request_payload"`
	RedactRequestPayloadFields []string `json:"redact_request_payload_fields"`
	RedactHeaders              []string `json:"redact_headers"`
	RedactCommandInputFields   []string `json:"redact_command_input_fields"`
}

// ErrorMonitoringRequest changes only the settings it sets. A redaction list
// replaces the entries added before, so an empty one removes them.
type ErrorMonitoringRequest struct {
	CaptureRequestPayload      *bool     `json:"capture_request_payload,omitempty"`
	RedactRequestPayloadFields *[]string `json:"redact_request_payload_fields,omitempty"`
	RedactHeaders              *[]string `json:"redact_headers,omitempty"`
	RedactCommandInputFields   *[]string `json:"redact_command_input_fields,omitempty"`
}

// errorMonitoringTurnedOn remembers the environments whose error monitoring a
// client turned on. Terraform uses one client for a whole apply, so it tells
// DisableDeletedErrorMonitoring that a replacement came first. The lock is held
// during the requests, so that the two cannot overlap.
type errorMonitoringTurnedOn struct {
	mu           sync.Mutex
	environments map[string]bool
}

// EnableErrorMonitoring turns error monitoring on. The API also accepts it for
// an environment that already has it, and then only changes the settings.
func (c *Client) EnableErrorMonitoring(ctx context.Context, environmentID string, req ErrorMonitoringRequest) (*EnvironmentErrorMonitoring, error) {
	var doc Document[EnvironmentErrorMonitoring]
	c.errorMonitoringOn.mu.Lock()
	defer c.errorMonitoringOn.mu.Unlock()
	if err := c.do(ctx, "POST", Pathf("/environments/%s/error-monitoring", environmentID), req, &doc); err != nil {
		return nil, err
	}
	if c.errorMonitoringOn.environments == nil {
		c.errorMonitoringOn.environments = map[string]bool{}
	}
	c.errorMonitoringOn.environments[environmentID] = true
	return &doc.Data, nil
}

// DisableErrorMonitoring turns error monitoring off. Laravel Cloud keeps the
// settings for when it is turned on again.
func (c *Client) DisableErrorMonitoring(ctx context.Context, environmentID string) error {
	return c.do(ctx, "DELETE", Pathf("/environments/%s/error-monitoring", environmentID), nil, nil)
}

// DisableDeletedErrorMonitoring turns error monitoring off for a resource that
// is deleted. It does nothing when this client turned it on: another resource
// for the same environment, such as a replacement with create_before_destroy,
// needs it to stay on.
func (c *Client) DisableDeletedErrorMonitoring(ctx context.Context, environmentID string) error {
	c.errorMonitoringOn.mu.Lock()
	defer c.errorMonitoringOn.mu.Unlock()
	if c.errorMonitoringOn.environments[environmentID] {
		return nil
	}
	return c.DisableErrorMonitoring(ctx, environmentID)
}
