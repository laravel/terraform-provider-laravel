package client

import (
	"context"
)

func (c *Client) ListCommands(ctx context.Context, environmentID string) ([]CommandData, error) {
	return listAll[CommandData](ctx, c, Pathf("/environments/%s/commands", environmentID))
}

func (c *Client) GetCommand(ctx context.Context, id string) (*CommandData, error) {
	var doc Document[CommandData]
	// include=environment is required to recover the parent id on import.
	if err := c.do(ctx, "GET", Pathf("/commands/%s?include=environment", id), nil, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) CreateCommand(ctx context.Context, environmentID string, req CreateCommandRequest) (*CommandData, error) {
	var doc Document[CommandData]
	if err := c.do(ctx, "POST", Pathf("/environments/%s/commands", environmentID), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}
