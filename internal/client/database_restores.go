package client

import (
	"context"
)

func (c *Client) CreateDatabaseRestore(ctx context.Context, databaseClusterID string, req CreateDatabaseRestoreRequest) (*DatabaseClusterData, error) {
	var doc Document[DatabaseClusterData]
	if err := c.do(ctx, "POST", Pathf("/databases/clusters/%s/restore", databaseClusterID), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}
