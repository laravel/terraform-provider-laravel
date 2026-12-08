package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
)

// ListIPAddresses returns Laravel Cloud's egress addresses for firewall
// allowlisting. A non-empty region limits the result to that region and is
// rejected with a 422 if the region does not exist; an empty region returns
// every region's addresses.
//
// GET /ip is absent from the OpenAPI spec -- it is unauthenticated and sits
// outside the token-authed public.* route group -- but it is live and documented
// in prose at https://laravel.com/cloud/docs/network. Unlike every other route it
// returns a bare object rather than a JSON:API document, keyed by region without
// a region filter. With one, see regionAddresses.
//
// The result is sorted because Go randomises map iteration order, and an unstable
// order would surface as a spurious diff on every refresh. IPv6 entries are CIDR
// blocks rather than single addresses.
func (c *Client) ListIPAddresses(ctx context.Context, region string) ([]string, error) {
	if region != "" {
		var raw json.RawMessage
		if err := c.do(ctx, "GET", Pathf("/ip").withQuery("?region="+url.QueryEscape(region)), nil, &raw); err != nil {
			return nil, err
		}
		one, err := regionAddresses(raw, region)
		if err != nil {
			return nil, err
		}
		return sortedAddresses(one), nil
	}

	var byRegion IPAddressesResponse
	if err := c.do(ctx, "GET", Pathf("/ip"), nil, &byRegion); err != nil {
		return nil, err
	}
	var all []string
	for _, r := range byRegion {
		all = append(all, sortedAddresses(r)...)
	}
	sort.Strings(all)
	return all, nil
}

// regionAddresses reads the response to a region-filtered GET /ip. It is
// usually the region's addresses, {"ipv4": [...], "ipv6": [...]}, but Laravel
// Cloud can also answer keyed by region, as it does without a filter, or with
// an empty array when it lists no addresses for the region. Read as the
// addresses directly, a keyed answer has neither field and would come back as
// an empty list.
func regionAddresses(raw json.RawMessage, region string) (RegionIPAddresses, error) {
	var one RegionIPAddresses
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return one, err
		}
		if len(items) > 0 {
			return one, fmt.Errorf("unexpected IP address response for %s: a list of %d items", region, len(items))
		}
		return one, nil
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return one, err
	}
	_, hasIPv4 := fields["ipv4"]
	_, hasIPv6 := fields["ipv6"]
	if hasIPv4 || hasIPv6 || len(fields) == 0 {
		return one, json.Unmarshal(raw, &one)
	}
	if entry, ok := fields[region]; ok {
		return one, json.Unmarshal(entry, &one)
	}
	// Keyed by region, without this one: it has no addresses.
	return one, nil
}

func sortedAddresses(r RegionIPAddresses) []string {
	out := make([]string, 0, len(r.IPv4)+len(r.IPv6))
	out = append(out, r.IPv4...)
	out = append(out, r.IPv6...)
	sort.Strings(out)
	return out
}
