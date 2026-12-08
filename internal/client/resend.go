package client

import (
	"context"
)

// AttachResend connects Resend to an environment, creating a sending key or
// reusing one from another environment.
func (c *Client) AttachResend(ctx context.Context, environmentID string, req AttachResendRequest) (*EnvironmentData, error) {
	var doc Document[EnvironmentData]
	if err := c.do(ctx, "POST", Pathf("/environments/%s/resend", environmentID), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

// UpdateResend changes the sender of an environment's Resend integration. The
// sending key cannot be changed in place.
func (c *Client) UpdateResend(ctx context.Context, environmentID string, req UpdateResendRequest) (*EnvironmentData, error) {
	var doc Document[EnvironmentData]
	if err := c.do(ctx, "PATCH", Pathf("/environments/%s/resend", environmentID), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) DetachResend(ctx context.Context, environmentID string) error {
	return c.do(ctx, "DELETE", Pathf("/environments/%s/resend", environmentID), nil, nil)
}

// ListResendDomains returns the organization's Resend sending domains.
func (c *Client) ListResendDomains(ctx context.Context) ([]ResendDomainData, error) {
	return listAll[ResendDomainData](ctx, c, Pathf("/resend/domains"))
}

// ListReusableResendKeys returns the sending keys of other environments that
// the environment can reuse when it attaches Resend.
func (c *Client) ListReusableResendKeys(ctx context.Context, environmentID string) ([]ReusableResendKey, error) {
	var resp struct {
		Data []ReusableResendKey `json:"data"`
	}
	if err := c.do(ctx, "GET", Pathf("/environments/%s/resend/keys", environmentID), nil, &resp); err != nil {
		return nil, err
	}
	return resp.Data, nil
}
