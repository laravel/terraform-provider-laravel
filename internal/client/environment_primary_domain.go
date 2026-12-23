package client

import (
	"context"
	"sync"
)

// primaryDomainsSet remembers the environments whose primary domain a client
// set. Terraform uses one client for a whole apply, so it tells
// ClearPrimaryDomain that a replacement came first. The lock is held during
// the requests, so that setting and clearing cannot overlap.
type primaryDomainsSet struct {
	mu           sync.Mutex
	environments map[string]bool
}

// GetPrimaryDomain returns the relationship to an environment's primary
// domain. It is reported without data when the environment has none.
func (c *Client) GetPrimaryDomain(ctx context.Context, environmentID string) (Relationship, error) {
	var doc Document[EnvironmentData]
	if err := c.do(ctx, "GET", Pathf("/environments/%s?include=primaryDomain", environmentID), nil, &doc); err != nil {
		return Relationship{}, err
	}
	if rel := doc.Data.Relationships.PrimaryDomain; rel != nil {
		return *rel, nil
	}
	return Relationship{}, nil
}

// SetPrimaryDomain makes a domain the primary domain of its environment,
// replacing the one it has. The API takes only a verified domain.
func (c *Client) SetPrimaryDomain(ctx context.Context, environmentID, domainID string) error {
	req := struct {
		DomainID string `json:"domain_id"`
	}{domainID}
	c.primaryDomains.mu.Lock()
	defer c.primaryDomains.mu.Unlock()
	if err := c.do(ctx, "PUT", Pathf("/environments/%s/primary-domain", environmentID), req, nil); err != nil {
		return err
	}
	if c.primaryDomains.environments == nil {
		c.primaryDomains.environments = map[string]bool{}
	}
	c.primaryDomains.environments[environmentID] = true
	return nil
}

// ClearPrimaryDomain leaves an environment without a primary domain. The
// domain itself stays. It does nothing when this client set the primary
// domain: with create_before_destroy, the replaced resource is destroyed after
// its replacement has set the one to keep, which can be the same domain.
func (c *Client) ClearPrimaryDomain(ctx context.Context, environmentID string) error {
	c.primaryDomains.mu.Lock()
	defer c.primaryDomains.mu.Unlock()
	if c.primaryDomains.environments[environmentID] {
		return nil
	}
	return c.do(ctx, "DELETE", Pathf("/environments/%s/primary-domain", environmentID), nil, nil)
}
