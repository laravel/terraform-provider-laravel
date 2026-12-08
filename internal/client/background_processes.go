package client

import (
	"context"
)

func (c *Client) ListBackgroundProcesses(ctx context.Context, instanceID string) ([]BackgroundProcessData, error) {
	return listAll[BackgroundProcessData](ctx, c, Pathf("/instances/%s/background-processes", instanceID))
}

// GetBackgroundProcess fetches a single background process. include=instance
// is required to get the relationships block; see GetInstance.
func (c *Client) GetBackgroundProcess(ctx context.Context, id string) (*BackgroundProcessData, error) {
	var doc Document[BackgroundProcessData]
	if err := c.do(ctx, "GET", Pathf("/background-processes/%s?include=instance", id), nil, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) CreateBackgroundProcess(ctx context.Context, instanceID string, req CreateBackgroundProcessRequest) (*BackgroundProcessData, error) {
	var doc Document[BackgroundProcessData]
	if err := c.do(ctx, "POST", Pathf("/instances/%s/background-processes", instanceID), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) UpdateBackgroundProcess(ctx context.Context, id string, req UpdateBackgroundProcessRequest) (*BackgroundProcessData, error) {
	var doc Document[BackgroundProcessData]
	if err := c.do(ctx, "PATCH", Pathf("/background-processes/%s", id), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) DeleteBackgroundProcess(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", Pathf("/background-processes/%s", id), nil, nil)
}
