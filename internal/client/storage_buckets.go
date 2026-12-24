package client

import (
	"context"
)

// ListStorageBuckets returns the organization's buckets. filters maps "type",
// "status" and "visibility" to a value each must contain; the API matches them
// as substrings, not exactly.
func (c *Client) ListStorageBuckets(ctx context.Context, filters map[string]string) ([]StorageBucketData, error) {
	return listAll[StorageBucketData](ctx, c, Pathf("/buckets").withQuery(filterQuery(filters)))
}

func (c *Client) GetStorageBucket(ctx context.Context, id string) (*StorageBucketData, error) {
	var doc Document[StorageBucketData]
	if err := c.do(ctx, "GET", Pathf("/buckets/%s", id), nil, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) CreateStorageBucket(ctx context.Context, req CreateStorageBucketRequest) (*StorageBucketData, error) {
	var doc Document[StorageBucketData]
	if err := c.do(ctx, "POST", Pathf("/buckets"), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) UpdateStorageBucket(ctx context.Context, id string, req UpdateStorageBucketRequest) (*StorageBucketData, error) {
	var doc Document[StorageBucketData]
	if err := c.do(ctx, "PATCH", Pathf("/buckets/%s", id), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) DeleteStorageBucket(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", Pathf("/buckets/%s", id), nil, nil)
}
