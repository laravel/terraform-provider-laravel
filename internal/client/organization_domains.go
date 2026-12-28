package client

import (
	"context"
	"strings"
)

// Organization domains are the domains whose DNS Laravel Cloud hosts for the
// organization: bought through Laravel Cloud, or registered elsewhere and
// pointed at its nameservers. The API reports only apex domains.

// dnsRecordsPath is the path of a domain's records, or of one of them.
func dnsRecordsPath(domainID string, recordID ...string) Path {
	return Pathf("/organization-domains/%s/dns-records"+strings.Repeat("/%s", len(recordID)), append([]string{domainID}, recordID...)...)
}

// ListOrganizationDomains returns the organization's domains, sorted by name.
// filters maps "name" to a value the domain's name must contain.
func (c *Client) ListOrganizationDomains(ctx context.Context, filters map[string]string) ([]OrganizationDomainData, error) {
	return listAll[OrganizationDomainData](ctx, c, Pathf("/organization-domains").withQuery(filterQuery(filters)))
}

func (c *Client) GetOrganizationDomain(ctx context.Context, id string) (*OrganizationDomainData, error) {
	var doc Document[OrganizationDomainData]
	if err := c.do(ctx, "GET", Pathf("/organization-domains/%s", id), nil, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

// ListDNSRecords returns the records added to a domain, sorted by name and
// type. It leaves out the records Laravel Cloud publishes for the environment
// hostnames connected to the domain.
func (c *Client) ListDNSRecords(ctx context.Context, domainID string) ([]DNSRecordData, error) {
	return listAll[DNSRecordData](ctx, c, dnsRecordsPath(domainID))
}

func (c *Client) GetDNSRecord(ctx context.Context, domainID, id string) (*DNSRecordData, error) {
	var doc Document[DNSRecordData]
	if err := c.do(ctx, "GET", dnsRecordsPath(domainID, id), nil, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) CreateDNSRecord(ctx context.Context, domainID string, req DNSRecordRequest) (*DNSRecordData, error) {
	var doc Document[DNSRecordData]
	if err := c.do(ctx, "POST", dnsRecordsPath(domainID), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

// UpdateDNSRecord replaces the record with the request: fields it leaves out
// are cleared.
func (c *Client) UpdateDNSRecord(ctx context.Context, domainID, id string, req DNSRecordRequest) (*DNSRecordData, error) {
	var doc Document[DNSRecordData]
	if err := c.do(ctx, "PUT", dnsRecordsPath(domainID, id), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) DeleteDNSRecord(ctx context.Context, domainID, id string) error {
	return c.do(ctx, "DELETE", dnsRecordsPath(domainID, id), nil, nil)
}

// subdomainPath is the path of a domain's subdomain. It asks for the
// environment or the domain the subdomain points at, which the API leaves out
// otherwise.
func subdomainPath(domainID, id string) Path {
	return Pathf("/organization-domains/%s/subdomains/%s?include=environment,redirectDomain", domainID, id)
}

// ListOrganizationSubdomains returns the subdomains added to a domain, sorted
// by name. It leaves out a subdomain with nameservers of its own, which is a
// domain of its own.
func (c *Client) ListOrganizationSubdomains(ctx context.Context, domainID string) ([]OrganizationSubdomainData, error) {
	return listAll[OrganizationSubdomainData](ctx, c, Pathf("/organization-domains/%s/subdomains", domainID))
}

func (c *Client) GetOrganizationSubdomain(ctx context.Context, domainID, id string) (*OrganizationSubdomainData, error) {
	var doc Document[OrganizationSubdomainData]
	if err := c.do(ctx, "GET", subdomainPath(domainID, id), nil, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) CreateOrganizationSubdomain(ctx context.Context, domainID string, req CreateOrganizationSubdomainRequest) (*OrganizationSubdomainData, error) {
	var doc Document[OrganizationSubdomainData]
	path := Pathf("/organization-domains/%s/subdomains?include=environment,redirectDomain", domainID)
	c.subdomainWrites.Lock()
	defer c.subdomainWrites.Unlock()
	if err := c.do(ctx, "POST", path, req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

// UpdateOrganizationSubdomain changes where a subdomain points. A wildcard
// left out is turned off.
func (c *Client) UpdateOrganizationSubdomain(ctx context.Context, domainID, id string, req SubdomainConnection) (*OrganizationSubdomainData, error) {
	var doc Document[OrganizationSubdomainData]
	c.subdomainWrites.Lock()
	defer c.subdomainWrites.Unlock()
	if err := c.do(ctx, "PUT", subdomainPath(domainID, id), req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) DeleteOrganizationSubdomain(ctx context.Context, domainID, id string) error {
	c.subdomainWrites.Lock()
	defer c.subdomainWrites.Unlock()
	return c.do(ctx, "DELETE", Pathf("/organization-domains/%s/subdomains/%s", domainID, id), nil, nil)
}

type OrganizationSubdomainData struct {
	ID         string                          `json:"id"`
	Type       string                          `json:"type"`
	Attributes OrganizationSubdomainAttributes `json:"attributes"`
	// Relationships says where the subdomain points. Neither is set for a
	// subdomain that is not connected, or whose environment or domain the
	// token cannot view.
	Relationships OrganizationSubdomainRelationships `json:"relationships"`
}

type OrganizationSubdomainAttributes struct {
	// Name is fully qualified, such as docs.example.com.
	Name string `json:"name"`
}

type OrganizationSubdomainRelationships struct {
	Environment    Relationship `json:"environment"`
	RedirectDomain Relationship `json:"redirectDomain"`
}

// CreateOrganizationSubdomainRequest adds a subdomain. Subdomain is its label,
// such as docs for docs.example.com.
type CreateOrganizationSubdomainRequest struct {
	Subdomain string `json:"subdomain"`
	SubdomainConnection
}

// SubdomainConnection says where a subdomain points. With mode "environment",
// EnvironmentID serves it, and every name under it too with Wildcard. With mode
// "redirect", it redirects to RedirectDomainID.
type SubdomainConnection struct {
	Mode             string  `json:"mode"`
	EnvironmentID    *string `json:"environment_id,omitempty"`
	Wildcard         *bool   `json:"wildcard,omitempty"`
	RedirectDomainID *string `json:"redirect_domain_id,omitempty"`
}

type OrganizationDomainData struct {
	ID         string                       `json:"id"`
	Type       string                       `json:"type"`
	Attributes OrganizationDomainAttributes `json:"attributes"`
}

type OrganizationDomainAttributes struct {
	Name string `json:"name"`
	// Source is "registered" for a domain bought through Laravel Cloud and
	// "external" for one registered elsewhere.
	Source string `json:"source"`
	// NameserversVerifiedAt is when the domain was confirmed to point at
	// Laravel Cloud's nameservers, or null if it has not been.
	NameserversVerifiedAt *string `json:"nameservers_verified_at"`
	// Registration is null for an external domain.
	Registration *OrganizationDomainRegistration `json:"registration"`
	CreatedAt    *string                         `json:"created_at"`
}

type OrganizationDomainRegistration struct {
	Status           string  `json:"status"`
	AutorenewEnabled bool    `json:"autorenew_enabled"`
	ExpiresAt        *string `json:"expires_at"`
}

type DNSRecordData struct {
	ID         string              `json:"id"`
	Type       string              `json:"type"`
	Attributes DNSRecordAttributes `json:"attributes"`
}

type DNSRecordAttributes struct {
	Type string `json:"type"`
	// Name is fully qualified, lowercase and without a trailing dot.
	Name string `json:"name"`
	// Value is the record's value as served: an SRV value is "weight port
	// target" and a CAA value is `flags tag "value"`.
	Value string `json:"value"`
	// TTL is null when the record uses the default of 300 seconds.
	TTL *int64 `json:"ttl"`
	// Priority is set for MX and SRV records only.
	Priority  *int64  `json:"priority"`
	CreatedAt *string `json:"created_at"`
	UpdatedAt *string `json:"updated_at"`
}

// DNSRecordRequest creates a record, or replaces one. Name may be "@", a name
// relative to the domain or a fully qualified one. For an SRV record Value is
// the target, and Weight and Port are required; for a CAA record Value is the
// value without its quotes, Tag is required and Flags defaults to 0.
type DNSRecordRequest struct {
	Type     string  `json:"type"`
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	TTL      *int64  `json:"ttl,omitempty"`
	Priority *int64  `json:"priority,omitempty"`
	Weight   *int64  `json:"weight,omitempty"`
	Port     *int64  `json:"port,omitempty"`
	Tag      *string `json:"tag,omitempty"`
	Flags    *int64  `json:"flags,omitempty"`
}
