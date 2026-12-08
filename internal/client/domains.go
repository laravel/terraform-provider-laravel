package client

import (
	"context"
)

func (c *Client) ListDomains(ctx context.Context, environmentID string) ([]DomainData, error) {
	return listAll[DomainData](ctx, c, Pathf("/environments/%s/domains", environmentID))
}

// GetDomain fetches a single domain. include=environment is required to get
// the relationships block; see GetInstance.
func (c *Client) GetDomain(ctx context.Context, id string) (*DomainData, error) {
	var doc Document[DomainData]
	if err := c.do(ctx, "GET", Pathf("/domains/%s?include=environment", id), nil, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) CreateDomain(ctx context.Context, environmentID string, req CreateDomainRequest) (*DomainData, error) {
	var doc Document[DomainData]
	if err := c.do(ctx, "POST", Pathf("/environments/%s/domains", environmentID), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) UpdateDomain(ctx context.Context, id string, req UpdateDomainRequest) (*DomainData, error) {
	var doc Document[DomainData]
	if err := c.do(ctx, "PATCH", Pathf("/domains/%s", id), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

// VerifyDomain checks the domain's DNS records now and returns the domain.
// The API checks at most once a minute per domain; a request within that
// minute returns the domain as it is.
func (c *Client) VerifyDomain(ctx context.Context, id string) (*DomainData, error) {
	var doc Document[DomainData]
	if err := c.do(ctx, "POST", Pathf("/domains/%s/verify", id), nil, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) DeleteDomain(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", Pathf("/domains/%s", id), nil, nil)
}
