package client

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// These tests assert that the client structs decode payloads shaped like the
// current Laravel Cloud public API responses. They guard the field-tag fixes
// made when aligning the provider with the API and run fully offline.

func TestEnvironmentAttributes_Unmarshal(t *testing.T) {
	// The API returns php_major_version (not php_version), a vanity_domain
	// string, and the uses_vanity_domain and uses_purge_edge_cache_on_deploy
	// flags. One flag is true and the other false, so a swapped tag fails.
	const body = `{
		"name": "production",
		"slug": "production",
		"status": "running",
		"php_major_version": "8.4",
		"vanity_domain": "prod-abc.laravel.cloud",
		"uses_vanity_domain": true,
		"uses_purge_edge_cache_on_deploy": false,
		"created_from_automation": true,
		"uses_octane": true
	}`

	var attrs EnvironmentAttributes
	if err := json.Unmarshal([]byte(body), &attrs); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if attrs.PHPMajorVersion != "8.4" {
		t.Errorf("PHPMajorVersion = %q, want %q", attrs.PHPMajorVersion, "8.4")
	}
	if attrs.VanityDomain == nil || *attrs.VanityDomain != "prod-abc.laravel.cloud" {
		t.Errorf("VanityDomain = %v, want prod-abc.laravel.cloud", attrs.VanityDomain)
	}
	if attrs.Status != "running" {
		t.Errorf("Status = %q, want running", attrs.Status)
	}
	if !attrs.CreatedFromAutomation {
		t.Error("CreatedFromAutomation = false, want true")
	}
	if attrs.UsesVanityDomain == nil || !*attrs.UsesVanityDomain {
		t.Errorf("UsesVanityDomain = %v, want true", attrs.UsesVanityDomain)
	}
	if attrs.UsesPurgeEdgeCacheOnDeploy == nil || *attrs.UsesPurgeEdgeCacheOnDeploy {
		t.Errorf("UsesPurgeEdgeCacheOnDeploy = %v, want false", attrs.UsesPurgeEdgeCacheOnDeploy)
	}
}

func TestEnvironmentAttributes_NoVanityDomain(t *testing.T) {
	var attrs EnvironmentAttributes
	if err := json.Unmarshal([]byte(`{"name":"staging","vanity_domain":null}`), &attrs); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if attrs.VanityDomain != nil {
		t.Errorf("VanityDomain = %v, want nil", attrs.VanityDomain)
	}
	// A response without the flags leaves them nil, so state keeps its value.
	if attrs.UsesVanityDomain != nil || attrs.UsesPurgeEdgeCacheOnDeploy != nil {
		t.Errorf("UsesVanityDomain = %v, UsesPurgeEdgeCacheOnDeploy = %v, want both nil",
			attrs.UsesVanityDomain, attrs.UsesPurgeEdgeCacheOnDeploy)
	}
}

func TestBackgroundProcessAttributes_ConfigIsArray(t *testing.T) {
	// The API echoes config back as an array of objects even though it is sent
	// as a single object; json.RawMessage must tolerate the array shape.
	const body = `{
		"type": "worker",
		"processes": 2,
		"config": [{"connection": "redis", "queue": "default"}],
		"strategy_type": "queue_size",
		"strategy_threshold": 100
	}`

	var attrs BackgroundProcessAttributes
	if err := json.Unmarshal([]byte(body), &attrs); err != nil {
		t.Fatalf("unmarshal with array config: %v", err)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(attrs.Config)), "[") {
		t.Errorf("Config = %s, want a JSON array", attrs.Config)
	}
	if attrs.StrategyThreshold == nil || *attrs.StrategyThreshold != 100 {
		t.Errorf("StrategyThreshold = %v, want 100", attrs.StrategyThreshold)
	}
}

func TestBackgroundProcessAttributes_NullStrategyThreshold(t *testing.T) {
	var attrs BackgroundProcessAttributes
	if err := json.Unmarshal([]byte(`{"type":"worker","processes":1,"strategy_threshold":null}`), &attrs); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if attrs.StrategyThreshold != nil {
		t.Errorf("StrategyThreshold = %v, want nil", attrs.StrategyThreshold)
	}
}

func TestDatabaseClusterAttributes_Connection(t *testing.T) {
	const body = `{
		"name": "db",
		"type": "laravel_mysql_84",
		"status": "available",
		"region": "us-east-2",
		"connection": {
			"hostname": "db.example.com",
			"port": 3306,
			"protocol": "tcp",
			"driver": "mysql",
			"username": "forge",
			"password": "secret"
		}
	}`

	var attrs DatabaseClusterAttributes
	if err := json.Unmarshal([]byte(body), &attrs); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if attrs.Connection == nil {
		t.Fatal("Connection = nil, want populated")
	}
	if attrs.Connection.Hostname != "db.example.com" || attrs.Connection.Port != 3306 {
		t.Errorf("Connection = %+v, want hostname db.example.com port 3306", *attrs.Connection)
	}
}

func TestDomainAttributes_CloudflareAndDowntime(t *testing.T) {
	const body = `{"name":"example.com","type":"root","cloudflare_strategy":"dns_proxy","downtime":false}`
	var attrs DomainAttributes
	if err := json.Unmarshal([]byte(body), &attrs); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if attrs.CloudflareStrategy == nil || *attrs.CloudflareStrategy != "dns_proxy" {
		t.Errorf("CloudflareStrategy = %v, want dns_proxy", attrs.CloudflareStrategy)
	}
	if attrs.Downtime == nil || *attrs.Downtime {
		t.Errorf("Downtime = %v, want false", attrs.Downtime)
	}
}

func TestDomainAttributes_DNSRecordsAreObjects(t *testing.T) {
	// The public spec types these as strings, but the API returns each single
	// record as a {type, name, value} object, or null when it isn't needed.
	// Decoding them as strings failed every read of such a domain.
	const body = `{"name":"example.com","dns_records":{
		"ssl":[{"type":"TXT","name":"_acme-challenge.example.com","value":"ssl-token"}],
		"pre_verification":{"type":"TXT","name":"_cf-custom-hostname.example.com","value":"verify-token"},
		"origin":null,
		"origin_cname":{"type":"CNAME","name":"example.com","value":"origin.example.net"},
		"dcv":null
	}}`
	var attrs DomainAttributes
	if err := json.Unmarshal([]byte(body), &attrs); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	r := attrs.DNSRecords
	if r.OriginCNAME == nil || *r.OriginCNAME != (DomainDNSRecord{Type: "CNAME", Name: "example.com", Value: "origin.example.net"}) {
		t.Errorf("OriginCNAME = %+v", r.OriginCNAME)
	}
	if r.PreVerification == nil || r.PreVerification.Value != "verify-token" {
		t.Errorf("PreVerification = %+v", r.PreVerification)
	}
	if r.Origin != nil || r.DCV != nil {
		t.Errorf("Origin = %+v, DCV = %+v, want nil", r.Origin, r.DCV)
	}
}

func TestDomainAttributes_Verified(t *testing.T) {
	const verified = `"hostname_status":"verified","ssl_status":"verified","origin_status":"verified"`
	const pending = `"hostname_status":"verified","ssl_status":"pending","origin_status":"pending"`
	for name, tc := range map[string]struct {
		body           string
		root, everyone bool
	}{
		"alone":            {`{` + verified + `,"www":null,"wildcard":null}`, true, true},
		"pending":          {`{` + pending + `}`, false, false},
		"www pending":      {`{` + verified + `,"www":{` + pending + `}}`, true, false},
		"wildcard pending": {`{` + verified + `,"www":{` + verified + `},"wildcard":{` + pending + `}}`, true, false},
		"all verified":     {`{` + verified + `,"www":{` + verified + `},"wildcard":{` + verified + `}}`, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			var attrs DomainAttributes
			if err := json.Unmarshal([]byte(tc.body), &attrs); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if got := attrs.RootVerified(); got != tc.root {
				t.Errorf("RootVerified() = %t, want %t", got, tc.root)
			}
			if got := attrs.Verified(); got != tc.everyone {
				t.Errorf("Verified() = %t, want %t", got, tc.everyone)
			}
		})
	}
}

// The API keeps the settings an update leaves out, so each must be left out
// unless it is meant, and only an explicit null removes the redirect.
func TestUpdateDomainRequest_OmitsWhatIsUnset(t *testing.T) {
	off := false
	for want, req := range map[string]UpdateDomainRequest{
		`{}`:                                  {},
		`{"verification_method":"real_time"}`: {VerificationMethod: "real_time"},
		`{"www_redirect":"root_to_www"}`:      {WWWRedirect: &NullableString{Value: "root_to_www"}},
		`{"www_redirect":null,"wildcard_enabled":false}`: {WWWRedirect: &NullableString{Null: true}, WildcardEnabled: &off},
	} {
		got, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestOrganizationAttributes_Slug(t *testing.T) {
	var attrs OrganizationAttributes
	if err := json.Unmarshal([]byte(`{"name":"Acme","slug":"acme"}`), &attrs); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if attrs.Slug != "acme" {
		t.Errorf("Slug = %q, want acme", attrs.Slug)
	}
}

func TestInstanceAttributes_ManagedQueue(t *testing.T) {
	const body = `{
		"name": "queue",
		"type": "managed_queue",
		"size": "worker-1",
		"scaling_type": "fixed",
		"min_replicas": 1,
		"max_replicas": 1,
		"visibility_timeout": 30,
		"polling_interval": 5,
		"paused": false,
		"is_default": true,
		"queue_status": "available"
	}`

	var attrs InstanceAttributes
	if err := json.Unmarshal([]byte(body), &attrs); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if attrs.InstanceType != "managed_queue" {
		t.Errorf("InstanceType = %q, want managed_queue", attrs.InstanceType)
	}
	if attrs.VisibilityTimeout == nil || *attrs.VisibilityTimeout != 30 {
		t.Errorf("VisibilityTimeout = %v, want 30", attrs.VisibilityTimeout)
	}
	if attrs.IsDefault == nil || !*attrs.IsDefault {
		t.Errorf("IsDefault = %v, want true", attrs.IsDefault)
	}
	// The spec types queue_status as a bare string enum. It must land in the
	// struct unquoted -- storing the raw JSON put literal quotes into state.
	if attrs.QueueStatus.Value != "available" {
		t.Errorf("QueueStatus = %q, want available", attrs.QueueStatus.Value)
	}
}

// TestInstanceAttributes_QueueStatusNonString pins the defensive path: if the
// API ever answers with something other than a string, the instance read must
// still succeed rather than failing to decode entirely.
func TestInstanceAttributes_QueueStatusNonString(t *testing.T) {
	var attrs InstanceAttributes
	body := `{"name":"queue","queue_status":{"available":0,"delayed":2}}`
	if err := json.Unmarshal([]byte(body), &attrs); err != nil {
		t.Fatalf("unmarshal must not fail on a non-string queue_status: %v", err)
	}
	if attrs.QueueStatus.Value != `{"available":0,"delayed":2}` {
		t.Errorf("QueueStatus = %q, want the raw JSON preserved", attrs.QueueStatus.Value)
	}
}

// TestInstanceAttributes_QueueStatusNull covers a non-queue instance.
func TestInstanceAttributes_QueueStatusNull(t *testing.T) {
	var attrs InstanceAttributes
	if err := json.Unmarshal([]byte(`{"name":"web","queue_status":null}`), &attrs); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !attrs.QueueStatus.IsZero() {
		t.Errorf("QueueStatus = %q, want zero", attrs.QueueStatus.Value)
	}
}

func TestStorageBucketAttributes_CorsSettings(t *testing.T) {
	const body = `{
		"name": "assets",
		"type": "object_storage",
		"visibility": "public",
		"allowed_origins": ["https://a.com"],
		"cors_settings": {"allowed_origins": ["https://a.com"], "max_age_seconds": 3600}
	}`

	var attrs StorageBucketAttributes
	if err := json.Unmarshal([]byte(body), &attrs); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(attrs.AllowedOrigins) != 1 || attrs.AllowedOrigins[0] != "https://a.com" {
		t.Errorf("AllowedOrigins = %v, want [https://a.com]", attrs.AllowedOrigins)
	}
	if len(attrs.CorsSettings) == 0 {
		t.Error("CorsSettings is empty, want raw JSON object")
	}
}

// GET /meta/regions names the identifier "region", not "name", and returns a
// country slug for "flag" rather than an emoji. This fixture is a verbatim
// element from the live response. The previous version of this test invented a
// "name" key and asserted an emoji, and never checked the identifier at all --
// so it passed while the identifier decoded to "" and every consumer that fed
// it to a resource's region argument sent an empty string and got a 422.
func TestRegionInfo_UsesRealResponseKeys(t *testing.T) {
	var r RegionInfo
	if err := json.Unmarshal([]byte(`{"region":"us-east-2","label":"US East (Ohio)","flag":"us"}`), &r); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if r.Name != "us-east-2" {
		t.Errorf("Name = %q, want %q -- the JSON key is \"region\"", r.Name, "us-east-2")
	}
	if r.Label != "US East (Ohio)" {
		t.Errorf("Label = %q, want %q", r.Label, "US East (Ohio)")
	}
	if r.Flag != "us" {
		t.Errorf("Flag = %q, want %q (a country slug, not an emoji)", r.Flag, "us")
	}
}

// A payload carrying "name" is not something the API produces; if one ever
// appears the identifier must stay empty rather than silently half-decoding.
func TestRegionInfo_IgnoresLegacyNameKey(t *testing.T) {
	var r RegionInfo
	if err := json.Unmarshal([]byte(`{"name":"us-east-2","label":"Ohio","flag":"us"}`), &r); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if r.Name != "" {
		t.Errorf("Name = %q, want empty -- only \"region\" carries the identifier", r.Name)
	}
}

func TestDocumentEnvelope_Organization(t *testing.T) {
	// Exercises the full JSON:API document path used by the client.
	const body = `{"data":{"id":"org_1","type":"organizations","attributes":{"name":"Acme","slug":"acme"}}}`
	var doc Document[OrganizationData]
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if doc.Data.ID != "org_1" || doc.Data.Attributes.Slug != "acme" {
		t.Errorf("doc.Data = %+v, want id org_1 slug acme", doc.Data)
	}
}

// A requested to-one relationship comes back as data: null when nothing is
// related, which must not read the same as a relationship left out.
func TestRelationshipReported(t *testing.T) {
	var env struct {
		Relationships struct {
			Branch      Relationship `json:"branch"`
			Detached    Relationship `json:"detached"`
			Unrequested Relationship `json:"unrequested"`
			Missing     Relationship `json:"missing"`
		} `json:"relationships"`
	}
	payload := `{"relationships": {
		"branch": {"data": {"type": "branches", "id": "br-1"}},
		"detached": {"data": null},
		"unrequested": {"links": {}}
	}}`
	if err := json.Unmarshal([]byte(payload), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	r := env.Relationships
	if !r.Branch.Reported || r.Branch.RelatedID() != "br-1" {
		t.Errorf("branch = %+v, want reported br-1", r.Branch)
	}
	if !r.Detached.Reported || r.Detached.Data != nil {
		t.Errorf("detached = %+v, want reported with no data", r.Detached)
	}
	if r.Unrequested.Reported || r.Missing.Reported {
		t.Errorf("unrequested = %+v, missing = %+v, want neither reported", r.Unrequested, r.Missing)
	}
}

// The AWS role is reported, possibly as null, only where it applies; a
// response without it must not read as a removed role.
func TestEnvironmentAwsRoleDecoding(t *testing.T) {
	for _, tc := range []struct {
		name, payload     string
		reported          bool
		role, trustPolicy string
	}{
		{"set", `{"aws_role_arn": "arn:aws:iam::123456789012:role/app", "aws_trust_policy": "{}"}`, true, "arn:aws:iam::123456789012:role/app", "{}"},
		{"none set", `{"aws_role_arn": null, "aws_trust_policy": "{}"}`, true, "", "{}"},
		{"not reported", `{"name": "production"}`, false, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var a EnvironmentAttributes
			if err := json.Unmarshal([]byte(tc.payload), &a); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			role, policy := "", ""
			if a.AwsRoleArn.Value != nil {
				role = *a.AwsRoleArn.Value
			}
			if a.AwsTrustPolicy != nil {
				policy = *a.AwsTrustPolicy
			}
			if a.AwsRoleArn.Reported != tc.reported || role != tc.role || policy != tc.trustPolicy {
				t.Errorf("got reported=%v role=%q policy=%q, want reported=%v role=%q policy=%q",
					a.AwsRoleArn.Reported, role, policy, tc.reported, tc.role, tc.trustPolicy)
			}
		})
	}
}

// With a key attached under several disks, the API sends the list as an object
// with numeric keys.
func TestBucketKeysUnmarshal(t *testing.T) {
	for name, tc := range map[string]struct {
		body     string
		want     []string
		reported bool
	}{
		"list":        {`{"data": [{"id": "b", "meta": {"disk": "x"}}, {"id": "a", "meta": {"disk": "y"}}]}`, []string{"b x", "a y"}, true},
		"empty":       {`{"data": []}`, nil, true},
		"with gaps":   {`{"data": {"0": {"id": "b", "meta": {"disk": "x"}}, "10": {"id": "c", "meta": {"disk": "z"}}, "2": {"id": "a", "meta": {"disk": "y"}}}}`, []string{"b x", "a y", "c z"}, true},
		"null":        {`{"data": null}`, nil, false},
		"without one": {`{}`, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			var rel EnvironmentRelationships
			if err := json.Unmarshal([]byte(`{"bucketKeys": `+tc.body+`}`), &rel); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, k := range rel.BucketKeys.Data {
				got = append(got, k.ID+" "+k.Meta.Disk)
			}
			if !slices.Equal(got, tc.want) || rel.BucketKeys.Reported() != tc.reported {
				t.Errorf("got %v, reported %t; want %v, %t", got, rel.BucketKeys.Reported(), tc.want, tc.reported)
			}
		})
	}
	var rel EnvironmentRelationships
	if err := json.Unmarshal([]byte(`{"bucketKeys": {"data": "x"}}`), &rel); err == nil {
		t.Error("a string is neither a list nor an object, want an error")
	}
}

// A build add-on is sent as a bare slug, which keeps the version it has, unless
// a version is chosen for it.
func TestBuildAddonJSON(t *testing.T) {
	addons := []BuildAddon{{Slug: "ffmpeg"}, {Slug: "valkey-glide", Version: "1.3.0"}}
	const want = `["ffmpeg",{"name":"valkey-glide","version":"1.3.0"}]`
	got, err := json.Marshal(addons)
	if err != nil || string(got) != want {
		t.Fatalf("got %s, %v; want %s", got, err, want)
	}
	var back []BuildAddon
	if err := json.Unmarshal(got, &back); err != nil || !slices.Equal(back, addons) {
		t.Errorf("read back %v, %v; want %v", back, err, addons)
	}
}
