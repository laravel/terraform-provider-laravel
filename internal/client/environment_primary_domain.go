package client

import "context"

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
	return c.do(ctx, "PUT", Pathf("/environments/%s/primary-domain", environmentID), req, nil)
}

// ClearPrimaryDomain leaves an environment without a primary domain. The
// domain itself stays.
func (c *Client) ClearPrimaryDomain(ctx context.Context, environmentID string) error {
	return c.do(ctx, "DELETE", Pathf("/environments/%s/primary-domain", environmentID), nil, nil)
}
