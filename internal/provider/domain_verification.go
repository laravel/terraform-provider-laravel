package provider

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// The API checks a domain's DNS records at most once a minute, and answers
// POST /domains/{id}/verify within that minute with the domain as it is. The
// interval is a variable so the plan tests need not wait.
var domainVerifyInterval = time.Minute

// verificationTimeout is how many minutes to wait for a domain to verify.
func verificationTimeout(configured types.Int64) int64 {
	if configured.IsNull() || configured.IsUnknown() {
		return 30
	}
	return configured.ValueInt64()
}

var (
	errDomainNotVerified = errors.New("domain is not verified yet")
	errRedirectNotActive = errors.New("domain is verified but its redirect is not active yet")
)

// pollDomainVerification asks Cloud to check the domain's DNS records until it
// is verified, verification has failed, or the timeout has passed, and returns
// the domain as it last was. With rootToWWW, its root_to_www redirect has to be
// active too, which can take a moment longer.
func pollDomainVerification(ctx context.Context, c *client.Client, id string, timeoutMinutes int64, rootToWWW bool) (domain *client.DomainData, err error) {
	// One check a minute, the first right away.
	err = client.RetryOnConflict(ctx, int(timeoutMinutes)+1, domainVerifyInterval, func() error {
		d, err := c.VerifyDomain(ctx, id)
		if err != nil {
			return err
		}
		domain = d
		if d.Attributes.Verified() {
			if rootToWWW && d.Attributes.Redirect == nil {
				return errRedirectNotActive
			}
			return nil
		}
		if a := d.Attributes.ActionRequired; a != nil && *a == "failed" {
			return fmt.Errorf("verification failed")
		}
		return errDomainNotVerified
	}, func(err error) bool {
		return errors.Is(err, errDomainNotVerified) || errors.Is(err, errRedirectNotActive)
	})
	return domain, err
}

// verificationProblem says why the wait for a domain ended without it verified.
func verificationProblem(id string, timeoutMinutes int64, err error) string {
	if errors.Is(err, errDomainNotVerified) {
		return fmt.Sprintf("Domain %s was not verified within %d minutes", id, timeoutMinutes)
	}
	return fmt.Sprintf("Waiting for domain %s to verify stopped: %s", id, err)
}

// waitForDomainVerification waits for the domain as the plan asks, and returns
// it as it last was. Not getting there is a warning: the domain exists, and an
// error would taint it, so the next apply would replace it and its DNS records
// with it.
func waitForDomainVerification(ctx context.Context, c *client.Client, id string, plan DomainResourceModel, diags *diag.Diagnostics) *client.DomainData {
	timeoutMinutes := verificationTimeout(plan.VerificationTimeout)
	domain, err := pollDomainVerification(ctx, c, id, timeoutMinutes, plan.WWWRedirect.ValueString() == "root_to_www")
	if err == nil {
		return domain
	}
	if errors.Is(err, errRedirectNotActive) {
		diags.AddWarning("Domain redirect not active", fmt.Sprintf("Domain %s is verified, but Laravel Cloud did not report its "+
			"root_to_www redirect within %d minutes. The next plan shows whether it is active.", id, timeoutMinutes))
		return domain
	}
	records := "dns_records"
	if domain != nil && domain.Attributes.WWW != nil {
		records += " and www_dns_records"
	}
	if domain != nil && domain.Attributes.Wildcard != nil {
		records += " and wildcard_dns_records"
	}
	diags.AddWarning("Domain not verified", verificationProblem(id, timeoutMinutes, err)+". Create the records in "+records+" at your DNS provider; Laravel Cloud "+
		"keeps checking them. The statuses in state are the last ones Laravel Cloud reported.")
	return domain
}
