package client

import (
	"context"
)

// ListCaches returns the organization's caches. filters maps "type", "region"
// and "status" to a value each must contain; the API matches them as
// substrings, not exactly.
func (c *Client) ListCaches(ctx context.Context, filters map[string]string) ([]CacheData, error) {
	return listAll[CacheData](ctx, c, Pathf("/caches").withQuery(filterQuery(filters)))
}

func (c *Client) GetCache(ctx context.Context, id string) (*CacheData, error) {
	var doc Document[CacheData]
	if err := c.do(ctx, "GET", Pathf("/caches/%s", id), nil, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) CreateCache(ctx context.Context, req CreateCacheRequest) (*CacheData, error) {
	var doc Document[CacheData]
	if err := c.do(ctx, "POST", Pathf("/caches"), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) UpdateCache(ctx context.Context, id string, req UpdateCacheRequest) (*CacheData, error) {
	var doc Document[CacheData]
	if err := c.do(ctx, "PATCH", Pathf("/caches/%s", id), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) DeleteCache(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", Pathf("/caches/%s", id), nil, nil)
}
