package client

import (
	"context"
	"fmt"
	"strings"
	"unicode"
)

// Organization domains are the domains whose DNS Laravel Cloud hosts for the
// organization: bought through Laravel Cloud, or registered elsewhere and
// pointed at its nameservers. The API reports only apex domains.

// CheckPathID returns an error unless id can be one segment of a request
// path as it is. The client joins IDs into paths without escaping them, and
// url.JoinPath resolves "." and ".." while the client splits a query string
// off at "?", so an ID such as "../x" or "x?y" would send the request to
// another route.
func CheckPathID(id string) error {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\?#%") ||
		strings.IndexFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return fmt.Errorf("%q is not a valid ID: an ID can't be empty, \".\" or \"..\", or contain /, \\, ?, #, %% or spaces", id)
	}
	return nil
}

// dnsRecordsPath is the path of a domain's records, or of one of them.
func dnsRecordsPath(domainID string, recordID ...string) (string, error) {
	for _, id := range append([]string{domainID}, recordID...) {
		if err := CheckPathID(id); err != nil {
			return "", err
		}
	}
	return strings.Join(append([]string{"/organization-domains", domainID, "dns-records"}, recordID...), "/"), nil
}

// ListOrganizationDomains returns the organization's domains, sorted by name.
// filters maps "name" to a value the domain's name must contain.
func (c *Client) ListOrganizationDomains(ctx context.Context, filters map[string]string) ([]OrganizationDomainData, error) {
	return listAll[OrganizationDomainData](ctx, c, "/organization-domains"+filterQuery(filters))
}

func (c *Client) GetOrganizationDomain(ctx context.Context, id string) (*OrganizationDomainData, error) {
	if err := CheckPathID(id); err != nil {
		return nil, err
	}
	var doc Document[OrganizationDomainData]
	if err := c.do(ctx, "GET", "/organization-domains/"+id, nil, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

// ListDNSRecords returns the records added to a domain, sorted by name and
// type. It leaves out the records Laravel Cloud publishes for the environment
// hostnames connected to the domain.
func (c *Client) ListDNSRecords(ctx context.Context, domainID string) ([]DNSRecordData, error) {
	p, err := dnsRecordsPath(domainID)
	if err != nil {
		return nil, err
	}
	return listAll[DNSRecordData](ctx, c, p)
}

func (c *Client) GetDNSRecord(ctx context.Context, domainID, id string) (*DNSRecordData, error) {
	p, err := dnsRecordsPath(domainID, id)
	if err != nil {
		return nil, err
	}
	var doc Document[DNSRecordData]
	if err := c.do(ctx, "GET", p, nil, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) CreateDNSRecord(ctx context.Context, domainID string, req DNSRecordRequest) (*DNSRecordData, error) {
	p, err := dnsRecordsPath(domainID)
	if err != nil {
		return nil, err
	}
	var doc Document[DNSRecordData]
	if err := c.do(ctx, "POST", p, req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

// UpdateDNSRecord replaces the record with the request: fields it leaves out
// are cleared.
func (c *Client) UpdateDNSRecord(ctx context.Context, domainID, id string, req DNSRecordRequest) (*DNSRecordData, error) {
	p, err := dnsRecordsPath(domainID, id)
	if err != nil {
		return nil, err
	}
	var doc Document[DNSRecordData]
	if err := c.do(ctx, "PUT", p, req, &doc); err != nil {
		return nil, err
	}
	return &doc.Data, nil
}

func (c *Client) DeleteDNSRecord(ctx context.Context, domainID, id string) error {
	p, err := dnsRecordsPath(domainID, id)
	if err != nil {
		return err
	}
	return c.do(ctx, "DELETE", p, nil, nil)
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
