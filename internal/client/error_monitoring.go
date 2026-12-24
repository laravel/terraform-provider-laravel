package client

import (
	"context"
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

// EnableErrorMonitoring turns error monitoring on. The API also accepts it for
// an environment that already has it, and then only changes the settings.
func (c *Client) EnableErrorMonitoring(ctx context.Context, environmentID string, req ErrorMonitoringRequest) (*EnvironmentErrorMonitoring, error) {
	var doc Document[EnvironmentErrorMonitoring]
	if err := c.do(ctx, "POST", Pathf("/environments/%s/error-monitoring", environmentID), req, &doc); err != nil {
		return nil, err
	}
	c.errorMonitoringOn.Store(environmentID, true)
	return &doc.Data, nil
}

// TurnedErrorMonitoringOn reports whether this client turned an environment's
// error monitoring on. Terraform uses one client for a whole apply, so it tells
// the delete of a replaced resource that its replacement came first.
func (c *Client) TurnedErrorMonitoringOn(environmentID string) bool {
	_, ok := c.errorMonitoringOn.Load(environmentID)
	return ok
}

// DisableErrorMonitoring turns error monitoring off. Laravel Cloud keeps the
// settings for when it is turned on again.
func (c *Client) DisableErrorMonitoring(ctx context.Context, environmentID string) error {
	return c.do(ctx, "DELETE", Pathf("/environments/%s/error-monitoring", environmentID), nil, nil)
}
