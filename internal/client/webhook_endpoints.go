package client

import (
	"context"
)

type WebhookEndpointData struct {
	ID         string                    `json:"id"`
	Type       string                    `json:"type"`
	Attributes WebhookEndpointAttributes `json:"attributes"`
	// Relationships is reported only for what the request includes; see
	// GetWebhookEndpoint.
	Relationships WebhookEndpointRelationships `json:"relationships"`
}

type WebhookEndpointAttributes struct {
	URL     string   `json:"url"`
	Events  []string `json:"events"`
	Enabled bool     `json:"enabled"`
	// Secret signs the requests. It is returned by the create response only.
	Secret *string `json:"secret"`
}

type WebhookEndpointRelationships struct {
	// Subscribables are the environments whose events the webhook receives.
	Subscribables struct {
		Data []ResourceIdentifier `json:"data"`
	} `json:"subscribables"`
}

// EnvironmentIDs returns the IDs of the environments whose events the webhook
// receives.
func (w WebhookEndpointData) EnvironmentIDs() []string {
	var ids []string
	for _, s := range w.Relationships.Subscribables.Data {
		if s.Type == "environments" {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

type CreateWebhookEndpointRequest struct {
	URL     string   `json:"url"`
	Events  []string `json:"events"`
	Enabled bool     `json:"enabled"`
}

// UpdateWebhookEndpointRequest changes only the fields it sets. The API
// checks a URL it is sent even when it is the current one, so leave out what
// does not change.
type UpdateWebhookEndpointRequest struct {
	URL     *string  `json:"url,omitempty"`
	Events  []string `json:"events,omitempty"`
	Enabled *bool    `json:"enabled,omitempty"`
}

// GetWebhookEndpoint fetches a webhook. include=subscribables is what reports
// its environment.
func (c *Client) GetWebhookEndpoint(ctx context.Context, id string) (*WebhookEndpointData, error) {
	var doc Document[WebhookEndpointData]
	if err := c.do(ctx, "GET", Pathf("/webhook-endpoints/%s?include=subscribables", id), nil, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) CreateWebhookEndpoint(ctx context.Context, environmentID string, req CreateWebhookEndpointRequest) (*WebhookEndpointData, error) {
	var doc Document[WebhookEndpointData]
	if err := c.do(ctx, "POST", Pathf("/environments/%s/webhook-endpoints", environmentID), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) UpdateWebhookEndpoint(ctx context.Context, id string, req UpdateWebhookEndpointRequest) (*WebhookEndpointData, error) {
	var doc Document[WebhookEndpointData]
	if err := c.do(ctx, "PATCH", Pathf("/webhook-endpoints/%s", id), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) DeleteWebhookEndpoint(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", Pathf("/webhook-endpoints/%s", id), nil, nil)
}
