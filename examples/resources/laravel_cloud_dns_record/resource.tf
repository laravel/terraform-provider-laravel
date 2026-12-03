data "laravel_cloud_organization_domains" "example" {
  name = "example.com"
}

# The name filter matches as a substring, so pick the exact match out of the
# list. one() fails the plan if more than one domain matches.
locals {
  domain_id = one([for d in data.laravel_cloud_organization_domains.example.domains : d if d.name == "example.com"]).id
}

# Names are relative to the domain, or @ for the domain itself.
resource "laravel_cloud_dns_record" "mail" {
  domain_id = local.domain_id
  type      = "MX"
  name      = "@"
  value     = "mx1.mail.example.net"
  priority  = 10
}

resource "laravel_cloud_dns_record" "spf" {
  domain_id = local.domain_id
  type      = "TXT"
  name      = "@"
  value     = "v=spf1 include:mail.example.net -all"
  ttl       = 3600
}

resource "laravel_cloud_dns_record" "docs" {
  domain_id = local.domain_id
  type      = "CNAME"
  name      = "docs"
  value     = "example.github.io"
}

# SRV and CAA records take their extra fields on their own.
resource "laravel_cloud_dns_record" "sip" {
  domain_id = local.domain_id
  type      = "SRV"
  name      = "_sip._tcp"
  value     = "sip.example.net"
  priority  = 10
  weight    = 5
  port      = 5060
}

resource "laravel_cloud_dns_record" "letsencrypt" {
  domain_id = local.domain_id
  type      = "CAA"
  name      = "@"
  value     = "letsencrypt.org"
  tag       = "issue"
}
