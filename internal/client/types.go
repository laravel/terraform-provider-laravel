package client

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
)

// ---------------------------------------------------------------------
// JSON:API envelope types
// ---------------------------------------------------------------------

// Document is a generic JSON:API top-level document.
type Document[T any] struct {
	Data     T                `json:"data"`
	Included []ResourceObject `json:"included,omitempty"`
}

// ListDocument wraps a JSON:API list response.
type ListDocument[T any] struct {
	Data     []T              `json:"data"`
	Included []ResourceObject `json:"included,omitempty"`
	Meta     ListMeta         `json:"meta"`
}

// ListMeta is the paginator metadata every Laravel Cloud collection response
// carries. Every list route in the public API is paginated, so a single request
// only ever returns the first page; LastPage is how the rest are discovered.
type ListMeta struct {
	CurrentPage int `json:"current_page"`
	LastPage    int `json:"last_page"`
	PerPage     int `json:"per_page"`
	Total       int `json:"total"`
}

// ResourceObject is a minimal JSON:API resource (used for included).
type ResourceObject struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	Attributes json.RawMessage `json:"attributes,omitempty"`
}

// ---------------------------------------------------------------------
// Application
// ---------------------------------------------------------------------

type ApplicationData struct {
	ID         string                `json:"id"`
	Type       string                `json:"type"`
	Attributes ApplicationAttributes `json:"attributes"`
	// Relationships is reported only for what the request includes; see
	// GetApplication.
	Relationships ApplicationRelationships `json:"relationships"`
	// DefaultEnvironmentClusterID is the dedicated cluster the default
	// environment runs on, resolved from the document's included section by
	// GetApplication. Nil on shared compute, or when it was not included.
	DefaultEnvironmentClusterID *string `json:"-"`
}

type ApplicationAttributes struct {
	Name         string  `json:"name"`
	Slug         string  `json:"slug"`
	Region       string  `json:"region"`
	SlackChannel *string `json:"slack_channel"`
	AvatarURL    *string `json:"avatar_url"`
	CreatedAt    *string `json:"created_at"`
	// Repository is reported as an object, not the "owner/name" string that
	// create and update accept. Null when the application has no repository.
	Repository *ApplicationRepository `json:"repository"`
	// RootDirectory is the repository subdirectory the application lives in;
	// null for the repository root.
	RootDirectory *string `json:"root_directory"`
	// Framework and Language are the default environment's. Notes is left out
	// when the token cannot view notes.
	Framework *string `json:"framework"`
	Language  *string `json:"language"`
	Notes     *string `json:"notes"`
	// SourceControlProviderType is the provider of the application's
	// repository (github, gitlab, gitlab_self_hosted or bitbucket); null
	// without a connected repository.
	SourceControlProviderType *string `json:"source_control_provider_type"`
}

// ApplicationRepository is the response-side repository object on an
// application.
type ApplicationRepository struct {
	FullName      string  `json:"full_name"`
	DefaultBranch *string `json:"default_branch"`
}

type CreateApplicationRequest struct {
	SourceControlProviderType *string `json:"source_control_provider_type,omitempty"`
	Repository                string  `json:"repository"`
	Name                      string  `json:"name"`
	Region                    string  `json:"region"`
	ClusterID                 *string `json:"cluster_id,omitempty"`
	// StarterKit creates the repository from a starter kit rather than using
	// an existing one.
	StarterKit    *string `json:"starter_kit,omitempty"`
	RootDirectory *string `json:"root_directory,omitempty"`
	// Serving and BuildCommand configure the default environment. Cloud uses
	// the build command only for a static site.
	Serving      *ServingRequest `json:"serving,omitempty"`
	BuildCommand *string         `json:"build_command,omitempty"`
	// Entrypoint is required when Cloud cannot detect one.
	Entrypoint *string `json:"entrypoint,omitempty"`
}

type UpdateApplicationRequest struct {
	SourceControlProviderType *string `json:"source_control_provider_type,omitempty"`
	Name                      *string `json:"name,omitempty"`
	Slug                      *string `json:"slug,omitempty"`
	DefaultEnvironmentID      *string `json:"default_environment_id,omitempty"`
	Repository                *string `json:"repository,omitempty"`
	// SlackChannel null turns Slack notifications off.
	SlackChannel *NullableString `json:"slack_channel,omitempty"`
}

// ---------------------------------------------------------------------
// Environment
// ---------------------------------------------------------------------

type EnvironmentData struct {
	ID         string                `json:"id"`
	Type       string                `json:"type"`
	Attributes EnvironmentAttributes `json:"attributes"`
	// Relationships carries the parent link, which is what makes import
	// work: the import id names this resource only.
	Relationships EnvironmentRelationships `json:"relationships"`
	// BranchName is resolved from the document's `included` section rather
	// than decoded directly: the API models the branch as a relationship
	// whose identifier carries only an id, while the provider tracks the
	// branch name. Empty when the API did not include it.
	BranchName string `json:"-"`
}

// EnvironmentAttributes mirrors EnvironmentResource.attributes in the public
// OpenAPI spec. Only fields the API actually returns belong here.
//
// sleep_timeout is accepted by PATCH but is *write-only*: it appears nowhere
// in the response. Decoding it here would silently yield the zero value on
// every read and overwrite the configured value in state, producing a plan
// that never converges. It is deliberately absent; see mapEnvironmentToState,
// which leaves the configured value untouched.
type EnvironmentAttributes struct {
	Name   string `json:"name"`
	Slug   string `json:"slug"`
	Status string `json:"status"`
	// Color, Timeout and ShutdownTimeout are pointers so that a response
	// without them keeps the prior value rather than reading as empty.
	Color           *string `json:"color,omitempty"`
	Timeout         *int64  `json:"timeout,omitempty"`
	ShutdownTimeout *int64  `json:"shutdown_timeout,omitempty"`
	// ClusterID is the dedicated cluster the environment runs on, as
	// environment create takes it; null on shared compute.
	ClusterID *string `json:"cluster_id"`
	// EdgeNetworkID is the edge network the environment serves traffic
	// through; null when it has none.
	EdgeNetworkID *string `json:"edge_network_id"`
	// AwsRoleArn and AwsTrustPolicy are reported only for an environment on a
	// dedicated cluster, in an organization with bring your own IAM role, to a
	// token that may view the environment. The role is then null when none is
	// set.
	AwsRoleArn     ReportedString `json:"aws_role_arn,omitzero"`
	AwsTrustPolicy *string        `json:"aws_trust_policy,omitempty"`
	// DeployHookURL is null when the deploy hook is off or the token lacks the
	// environment_deploy_hook.edit permission.
	DeployHookURL *string `json:"deploy_hook_url"`
	// PHPMajorVersion is the read-only major version returned by the API
	// (e.g. "8.4"). The writable php_version sent on update uses the
	// "8.4:1" form, so the two are deliberately distinct fields.
	PHPMajorVersion  string  `json:"php_major_version"`
	NodeVersion      string  `json:"node_version"`
	UsesPushToDeploy bool    `json:"uses_push_to_deploy"`
	UsesDeployHook   bool    `json:"uses_deploy_hook"`
	BuildCommand     *string `json:"build_command"`
	DeployCommand    *string `json:"deploy_command"`
	// VanityDomain is the read-only vanity domain hostname returned by the
	// API (empty/null when none).
	VanityDomain *string `json:"vanity_domain"`
	// UsesVanityDomain and UsesPurgeEdgeCacheOnDeploy are pointers so that a
	// response without them keeps the prior value rather than reading as
	// false.
	UsesVanityDomain           *bool `json:"uses_vanity_domain,omitempty"`
	UsesPurgeEdgeCacheOnDeploy *bool `json:"uses_purge_edge_cache_on_deploy,omitempty"`
	// UsesReadOnlyBuildToken and UsesHTTPBasicAuth are nil when not reported.
	// The basic auth password never is.
	UsesReadOnlyBuildToken *bool `json:"uses_read_only_build_token,omitempty"`
	UsesHTTPBasicAuth      *bool `json:"uses_http_basic_auth,omitempty"`
	UsesOctane             bool  `json:"uses_octane"`
	// UsesHibernation is whether sleep mode is on. The backend turns it off,
	// and still answers 200, when sleep_timeout is sent for an instance size
	// that cannot hibernate. Nil when not reported.
	UsesHibernation       *bool              `json:"uses_hibernation,omitempty"`
	NetworkSettings       EnvironmentNetwork `json:"network_settings"`
	CreatedFromAutomation bool               `json:"created_from_automation"`
	CreatedAt             *string            `json:"created_at"`
	// Serving is how the environment is served. Absent unless the
	// organization can serve static sites.
	Serving      *EnvironmentServing `json:"serving"`
	StartCommand *string             `json:"start_command"`
	// BuildAddons is the slugs of the installed build add-ons. Nil when not
	// reported, which keeps that apart from an environment without any.
	BuildAddons *[]string `json:"build_addons,omitempty"`
	// BuildAddonVersions is the version of each installed build add-on that
	// has versions, by slug. Nil when not reported.
	BuildAddonVersions        map[string]string `json:"build_addon_versions"`
	HibernationWakeUpInterval *int64            `json:"hibernation_wake_up_interval"`
	// Resend is null when Resend is not attached.
	Resend *EnvironmentResend `json:"resend"`
	// InternalNetworking says whether other environments on the same
	// dedicated cluster can reach this one over the private network.
	InternalNetworking *EnvironmentInternalNetworking `json:"internal_networking,omitempty"`
	// ErrorMonitoring is absent when error monitoring is not available for the
	// environment's framework.
	ErrorMonitoring *EnvironmentErrorMonitoring `json:"error_monitoring,omitempty"`
	// DisplayName is the name, or a preview environment's pull request title.
	DisplayName *string `json:"display_name"`
	Framework   *string `json:"framework"`
	Language    *string `json:"language"`
	// PostDeployCommand is reported only when the organization has post-deploy
	// commands and the environment is not a preview.
	PostDeployCommand ReportedString `json:"post_deploy_command,omitzero"`
	// PullRequest is set on a preview environment.
	PullRequest *EnvironmentPullRequest `json:"pull_request"`
	// EnvironmentVariables is the environment's variables, keys and plaintext
	// values both. There is no GET on /environments/{id}/variables -- that
	// route answers 405 and accepts POST only -- so this is the only way to
	// read them back, and the reason laravel_cloud_environment_variables can
	// detect drift at all.
	//
	// The API leaves the key out entirely when the token lacks the "View
	// environment variables" permission, so nil means unknown, not empty.
	EnvironmentVariables *[]EnvironmentVariable `json:"environment_variables,omitempty"`
}

// EnvironmentNetwork is the response-side network_settings object. The cache
// strategy is readable only from here -- there is no top-level cache_strategy
// attribute, even though PATCH accepts one under that name.
type EnvironmentNetwork struct {
	Cache struct {
		Strategy string `json:"strategy"`
	} `json:"cache"`
	ResponseHeaders EnvironmentResponseHeaders `json:"response_headers"`
	Firewall        EnvironmentFirewall        `json:"firewall"`
}

// EnvironmentResponseHeaders is network_settings.response_headers. The
// published schema leaves robots_tag out, but the API reports it.
type EnvironmentResponseHeaders struct {
	Frame       *string `json:"frame"`
	ContentType *string `json:"content_type"`
	RobotsTag   *string `json:"robots_tag"`
	HSTS        *HSTS   `json:"hsts"`
}

// HSTS is the Strict-Transport-Security setting. A null MaxAge means HSTS is
// off.
type HSTS struct {
	MaxAge            *int64 `json:"max_age"`
	IncludeSubdomains bool   `json:"include_subdomains"`
	Preload           bool   `json:"preload"`
}

// EnvironmentFirewall is the part of network_settings.firewall the provider
// manages. Pointers keep "not reported" apart from false.
type EnvironmentFirewall struct {
	BlockPath             *bool `json:"block_path"`
	BrowserIntegrityCheck *bool `json:"browser_integrity_check"`
}

// EnvironmentServing is the serving object: mode "process" for an application
// server, or "static" with the directory Root that is served. The published
// schema types it as a string, so a bare string is accepted as the mode.
type EnvironmentServing struct {
	Mode string  `json:"mode"`
	Root *string `json:"root"`
}

func (s *EnvironmentServing) UnmarshalJSON(b []byte) error {
	var mode string
	if err := json.Unmarshal(b, &mode); err == nil {
		*s = EnvironmentServing{Mode: mode}
		return nil
	}
	type plain EnvironmentServing
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*s = EnvironmentServing(p)
	return nil
}

// AttachID renders an id as a JSON string for the nullable attachment fields
// on UpdateEnvironmentRequest.
func AttachID(id string) json.RawMessage {
	b, err := json.Marshal(id)
	if err != nil {
		// json.Marshal of a string cannot fail; fall back to detaching
		// rather than emitting invalid JSON into the request body.
		return DetachID()
	}
	return b
}

// DetachID renders JSON null, which is how the API is told to detach a
// database, cache or websocket application from an environment.
func DetachID() json.RawMessage { return json.RawMessage("null") }

type CreateEnvironmentRequest struct {
	Branch        string  `json:"branch"`
	Name          string  `json:"name"`
	ClusterID     *string `json:"cluster_id,omitempty"`
	EdgeNetworkID *string `json:"edge_network_id,omitempty"`
	// Serving fixes how the environment is served. Without it, a new
	// environment of an application that has a static environment is static
	// too. Cloud uses BuildCommand only for a static site.
	Serving      *ServingRequest `json:"serving,omitempty"`
	BuildCommand *string         `json:"build_command,omitempty"`
}

// EnvironmentPullRequest is the pull request a preview environment deploys.
type EnvironmentPullRequest struct {
	Number       int64   `json:"number"`
	URL          *string `json:"url"`
	Title        *string `json:"title"`
	SourceBranch *string `json:"source_branch"`
	TargetBranch *string `json:"target_branch"`
	Status       string  `json:"status"`
	Draft        bool    `json:"draft"`
}

// ReportedString is a nullable response attribute that the API leaves out
// entirely in some cases. Reported says whether the key was there at all.
type ReportedString struct {
	Reported bool
	Value    *string
}

func (r *ReportedString) UnmarshalJSON(b []byte) error {
	r.Reported = true
	r.Value = nil
	if string(b) == "null" {
		return nil
	}
	return json.Unmarshal(b, &r.Value)
}

func (r ReportedString) MarshalJSON() ([]byte, error) {
	return json.Marshal(r.Value)
}

type UpdateEnvironmentRequest struct {
	Name             *string `json:"name,omitempty"`
	Slug             *string `json:"slug,omitempty"`
	Color            *string `json:"color,omitempty"`
	Branch           *string `json:"branch,omitempty"`
	UsesPushToDeploy *bool   `json:"uses_push_to_deploy,omitempty"`
	UsesDeployHook   *bool   `json:"uses_deploy_hook,omitempty"`
	Timeout          *int    `json:"timeout,omitempty"`
	PHPVersion       *string `json:"php_version,omitempty"`
	BuildCommand     *string `json:"build_command,omitempty"`
	NodeVersion      *string `json:"node_version,omitempty"`
	DeployCommand    *string `json:"deploy_command,omitempty"`
	// PostDeployCommand null clears it.
	PostDeployCommand *NullableString `json:"post_deploy_command,omitempty"`
	UsesVanityDomain  *bool           `json:"uses_vanity_domain,omitempty"`
	// These three are nullable in the spec: JSON null detaches the resource
	// from the environment. An empty string is not null and is rejected, so
	// they are raw JSON rather than *string -- see AttachID / DetachID.
	DatabaseSchemaID           json.RawMessage `json:"database_schema_id,omitempty"`
	CacheID                    json.RawMessage `json:"cache_id,omitempty"`
	WebsocketApplicationID     json.RawMessage `json:"websocket_application_id,omitempty"`
	UsesOctane                 *bool           `json:"uses_octane,omitempty"`
	SleepTimeout               *int            `json:"sleep_timeout,omitempty"`
	ShutdownTimeout            *int            `json:"shutdown_timeout,omitempty"`
	UsesPurgeEdgeCacheOnDeploy *bool           `json:"uses_purge_edge_cache_on_deploy,omitempty"`
	CacheStrategy              *string         `json:"cache_strategy,omitempty"`

	// Serving changes the served directory of a static site. The mode cannot
	// change after creation, so it is always the environment's current one.
	Serving      *ServingRequest `json:"serving,omitempty"`
	StartCommand *NullableString `json:"start_command,omitempty"`
	// BuildAddons replaces every add-on; an empty list removes them all. A
	// pointer so that empty list is sent rather than omitted. Only environment
	// update takes it.
	BuildAddons *[]BuildAddon `json:"build_addons,omitempty"`
	// HibernationWakeUpInterval null turns the periodic wake-up off.
	HibernationWakeUpInterval *NullableInt `json:"hibernation_wake_up_interval,omitempty"`
	// NightwatchToken null disconnects Nightwatch.
	NightwatchToken *NullableString `json:"nightwatch_token,omitempty"`
	// UsesReadOnlyBuildToken is refused for a repository that is not on GitHub.
	UsesReadOnlyBuildToken *bool `json:"uses_read_only_build_token,omitempty"`
	// HTTPBasicAuthPassword must be sent when UsesHTTPBasicAuth is true, and
	// cannot be sent otherwise.
	UsesHTTPBasicAuth     *bool   `json:"uses_http_basic_auth,omitempty"`
	HTTPBasicAuthPassword *string `json:"http_basic_auth_password,omitempty"`
	// AwsRoleArn null removes the role. Only environment update takes it.
	AwsRoleArn *NullableString `json:"aws_role_arn,omitempty"`
	// FilesystemKeys replaces every bucket attachment; an empty list detaches
	// them all. A pointer so that empty list is sent rather than omitted.
	FilesystemKeys             *[]FilesystemKeyAttachment `json:"filesystem_keys,omitempty"`
	ResponseHeadersFrame       *string                    `json:"response_headers_frame,omitempty"`
	ResponseHeadersContentType *string                    `json:"response_headers_content_type,omitempty"`
	ResponseHeadersRobotsTag   *string                    `json:"response_headers_robots_tag,omitempty"`
	// ResponseHeadersHSTS must carry all three of its fields.
	ResponseHeadersHSTS           *HSTSRequest `json:"response_headers_hsts,omitempty"`
	FirewallBlockPath             *bool        `json:"firewall_block_path,omitempty"`
	FirewallBrowserIntegrityCheck *bool        `json:"firewall_browser_integrity_check,omitempty"`
}

type ServingRequest struct {
	Mode string `json:"mode"`
	// Root null resets a static site to serving its top-level directory.
	Root NullableString `json:"root"`
}

// BuildAddon is one build add-on of an environment update. The API takes a
// bare slug, which keeps the version the add-on has, or a slug with a version.
type BuildAddon struct {
	Slug    string
	Version string
}

type versionedBuildAddon struct {
	Slug    string `json:"name"`
	Version string `json:"version"`
}

func (a BuildAddon) MarshalJSON() ([]byte, error) {
	if a.Version == "" {
		return json.Marshal(a.Slug)
	}
	return json.Marshal(versionedBuildAddon(a))
}

func (a *BuildAddon) UnmarshalJSON(b []byte) error {
	*a = BuildAddon{}
	if bytes.HasPrefix(b, []byte(`"`)) {
		return json.Unmarshal(b, &a.Slug)
	}
	return json.Unmarshal(b, (*versionedBuildAddon)(a))
}

// FilesystemKeyAttachment attaches a bucket to an environment through one of
// its access keys, under a disk name.
type FilesystemKeyAttachment struct {
	ID            string `json:"id"`
	Disk          string `json:"disk"`
	IsDefaultDisk bool   `json:"is_default_disk"`
}

// HSTSRequest is the HSTS setting as sent. MaxAge null turns HSTS off.
type HSTSRequest struct {
	MaxAge            NullableInt `json:"max_age"`
	IncludeSubdomains bool        `json:"include_subdomains"`
	Preload           bool        `json:"preload"`
}

// ---------------------------------------------------------------------
// Instance
// ---------------------------------------------------------------------

type InstanceData struct {
	ID         string             `json:"id"`
	Type       string             `json:"type"`
	Attributes InstanceAttributes `json:"attributes"`
	// Relationships carries the parent link, which is what makes import
	// work: the import id names this resource only.
	Relationships InstanceRelationships `json:"relationships"`
}

type InstanceAttributes struct {
	Name         string `json:"name"`
	InstanceType string `json:"type"`
	Size         string `json:"size"`
	ScalingType  string `json:"scaling_type"`
	// Nullable: an automatically scaled instance has no replica counts, and a
	// plain int would report 0 where the value is absent.
	MinReplicas                      *int64 `json:"min_replicas"`
	MaxReplicas                      *int64 `json:"max_replicas"`
	UsesScheduler                    bool   `json:"uses_scheduler"`
	ScalingCPUThresholdPercentage    *int   `json:"scaling_cpu_threshold_percentage"`
	ScalingMemoryThresholdPercentage *int   `json:"scaling_memory_threshold_percentage"`
	// Managed-queue fields (type == "managed_queue").
	SleepWithApp      *bool `json:"sleep_with_app"`
	VisibilityTimeout *int  `json:"visibility_timeout"`
	PollingInterval   *int  `json:"polling_interval"`
	ShutdownTimeout   *int  `json:"shutdown_timeout"`
	Paused            *bool `json:"paused"`
	IsDefault         *bool `json:"is_default"`
	// App-instance settings, stored on the environment: null for every other
	// instance type. HibernationTimeout is in minutes, and null when
	// hibernation is off.
	UsesOctane         *bool  `json:"uses_octane"`
	UsesInertiaSSR     *bool  `json:"uses_inertia_ssr"`
	HibernationTimeout *int64 `json:"hibernation_timeout"`
	// QueueStatus is a string enum per the spec (creating, updating,
	// available, deleting, deleted, unknown) or null. It is decoded through
	// QueueStatusValue rather than a plain *string so that a non-string
	// payload degrades to raw JSON instead of failing the whole decode.
	QueueStatus QueueStatusValue `json:"queue_status"`
	// QueueType is "standard" or "fifo", and null for non-queue instances.
	QueueType *string `json:"queue_type"`
	// RetireAt is when the instance's size is scheduled to be retired, and
	// RetiredAt when it was: a retired queue stops processing jobs.
	RetireAt  *string `json:"retire_at"`
	RetiredAt *string `json:"retired_at"`
	CreatedAt *string `json:"created_at"`
	// Probes holds the health checks configured on an app instance. Only the
	// checks and fields that were set are reported; null when none are.
	Probes *InstanceProbes `json:"probes"`
}

// InstanceProbes is the probes object, on both request and response. A check
// left nil falls back to the platform default.
type InstanceProbes struct {
	Startup   *InstanceProbe `json:"startup,omitempty"`
	Readiness *InstanceProbe `json:"readiness,omitempty"`
	Liveness  *InstanceProbe `json:"liveness,omitempty"`
}

// InstanceProbe is one health check. Unset fields take the platform default.
type InstanceProbe struct {
	Path     *string `json:"path,omitempty"`
	Port     *int64  `json:"port,omitempty"`
	Delay    *int64  `json:"delay,omitempty"`
	Interval *int64  `json:"interval,omitempty"`
	Timeout  *int64  `json:"timeout,omitempty"`
	Tries    *int64  `json:"tries,omitempty"`
}

type CreateInstanceRequest struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Size        string `json:"size"`
	ScalingType string `json:"scaling_type"`
	// MinReplicas/MaxReplicas are pointers because the API *rejects* them for
	// the "auto" scaling type ("Only applicable to the custom scaling type,
	// and rejected when used with auto"). They must be omittable.
	MinReplicas                      *int  `json:"min_replicas,omitempty"`
	MaxReplicas                      *int  `json:"max_replicas,omitempty"`
	UsesScheduler                    *bool `json:"uses_scheduler,omitempty"`
	ScalingCPUThresholdPercentage    *int  `json:"scaling_cpu_threshold_percentage,omitempty"`
	ScalingMemoryThresholdPercentage *int  `json:"scaling_memory_threshold_percentage,omitempty"`
	SleepWithApp                     *bool `json:"sleep_with_app,omitempty"`
	VisibilityTimeout                *int  `json:"visibility_timeout,omitempty"`
	ShutdownTimeout                  *int  `json:"shutdown_timeout,omitempty"`
	// PollingInterval is required for previous-generation managed queues and
	// ignored for current-generation (mq.*) ones. The OpenAPI spec omits it.
	PollingInterval *int `json:"polling_interval,omitempty"`
	// Fifo creates a FIFO managed queue. The API appends ".fifo" to the name,
	// and declines it for any other instance type.
	Fifo *bool `json:"fifo,omitempty"`
	// BackgroundProcesses must hold exactly one worker for a managed queue,
	// although the OpenAPI spec does not say so. Left out, the API fills in an
	// entry with no type or process count and then rejects it.
	BackgroundProcesses []CreateBackgroundProcessRequest `json:"background_processes,omitempty"`
}

type UpdateInstanceRequest struct {
	Name          *string `json:"name,omitempty"`
	Size          *string `json:"size,omitempty"`
	ScalingType   *string `json:"scaling_type,omitempty"`
	MinReplicas   *int    `json:"min_replicas,omitempty"`
	MaxReplicas   *int    `json:"max_replicas,omitempty"`
	UsesScheduler *bool   `json:"uses_scheduler,omitempty"`
	// The thresholds are nullable: null returns the instance to the platform
	// default.
	ScalingCPUThresholdPercentage    *NullableInt `json:"scaling_cpu_threshold_percentage,omitempty"`
	ScalingMemoryThresholdPercentage *NullableInt `json:"scaling_memory_threshold_percentage,omitempty"`
	SleepWithApp                     *bool        `json:"sleep_with_app,omitempty"`
	UsesOctane                       *bool        `json:"uses_octane,omitempty"`
	UsesInertiaSSR                   *bool        `json:"uses_inertia_ssr,omitempty"`
	// HibernationTimeout is in minutes; null turns hibernation off.
	HibernationTimeout *NullableInt `json:"hibernation_timeout,omitempty"`
	VisibilityTimeout  *int         `json:"visibility_timeout,omitempty"`
	ShutdownTimeout    *int         `json:"shutdown_timeout,omitempty"`
	// PollingInterval applies to previous-generation managed queues only; see
	// CreateInstanceRequest.
	PollingInterval *int `json:"polling_interval,omitempty"`

	// Probes replaces every health check at once: a check or field left out
	// returns to the platform default, and an empty object clears them all.
	Probes *InstanceProbes `json:"probes,omitempty"`
}

// ---------------------------------------------------------------------
// Domain
// ---------------------------------------------------------------------

type DomainData struct {
	ID         string           `json:"id"`
	Type       string           `json:"type"`
	Attributes DomainAttributes `json:"attributes"`
	// Relationships carries the parent link, which is what makes import
	// work: the import id names this resource only.
	Relationships DomainRelationships `json:"relationships"`
}

type DomainAttributes struct {
	Name               string  `json:"name"`
	DomainType         string  `json:"type"`
	Stage              string  `json:"stage"`
	HostnameStatus     string  `json:"hostname_status"`
	SSLStatus          string  `json:"ssl_status"`
	OriginStatus       string  `json:"origin_status"`
	Redirect           *string `json:"redirect"`
	CloudflareStrategy *string `json:"cloudflare_strategy"`
	Downtime           *bool   `json:"downtime"`
	WildcardEnabled    bool    `json:"wildcard_enabled"`
	// ActionRequired reports what the operator still has to do
	// (add_txt_records, add_dns_records, failed) before the domain verifies.
	ActionRequired *string `json:"action_required"`
	LastVerifiedAt *string `json:"last_verified_at"`
	// DNSRecords carries the records that must exist for the domain to
	// verify and serve. Without it there is no way to complete the domain
	// workflow from Terraform.
	DNSRecords DomainDNSRecords `json:"dns_records"`
	// WWW is the www. subdomain Cloud attaches alongside a root domain that
	// redirects to or from it, and Wildcard the *. subdomain; each is nil when
	// there is none. They have to verify too before the domain counts as
	// verified.
	WWW       *DomainHostStatus `json:"www"`
	Wildcard  *DomainHostStatus `json:"wildcard"`
	CreatedAt *string           `json:"created_at"`
}

// DomainHostStatus is the verification state of one hostname of a domain, and
// the records that hostname needs.
type DomainHostStatus struct {
	HostnameStatus string `json:"hostname_status"`
	SSLStatus      string `json:"ssl_status"`
	OriginStatus   string `json:"origin_status"`
	// DNSRecords of a wildcard leaves out the record for its certificate: that
	// is the dcv record of the domain itself.
	DNSRecords DomainDNSRecords `json:"dns_records"`
}

// Verified reports whether the hostname, its certificate and its origin are
// all verified.
func (h DomainHostStatus) Verified() bool {
	return h.HostnameStatus == "verified" && h.SSLStatus == "verified" && h.OriginStatus == "verified"
}

// RootVerified reports whether the domain itself is verified, leaving out its
// www. and wildcard subdomains.
func (a DomainAttributes) RootVerified() bool {
	return DomainHostStatus{HostnameStatus: a.HostnameStatus, SSLStatus: a.SSLStatus, OriginStatus: a.OriginStatus}.Verified()
}

// Verified reports whether the domain and, when it has them, its www. and
// wildcard subdomains are verified.
func (a DomainAttributes) Verified() bool {
	return a.RootVerified() && (a.WWW == nil || a.WWW.Verified()) && (a.Wildcard == nil || a.Wildcard.Verified())
}

// DomainDNSRecords is the dns_records object on a domain.
//
// The public spec types pre_verification, origin, origin_cname and dcv as
// strings, but the API returns each as a {type, name, value} record, or null
// when the domain needs no such record. Decoding them as strings failed every
// read of a domain that had one.
type DomainDNSRecords struct {
	SSL             []DomainSSLRecord `json:"ssl"`
	PreVerification *DomainDNSRecord  `json:"pre_verification"`
	Origin          *DomainDNSRecord  `json:"origin"`
	OriginCNAME     *DomainDNSRecord  `json:"origin_cname"`
	DCV             *DomainDNSRecord  `json:"dcv"`
}

// DomainDNSRecord is a single record the domain needs at the DNS provider.
type DomainDNSRecord struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

// DomainSSLRecord is one CNAME/TXT record required for SSL issuance.
type DomainSSLRecord struct {
	Type  string  `json:"type"`
	Name  *string `json:"name"`
	Value *string `json:"value"`
}

type CreateDomainRequest struct {
	Name               string  `json:"name"`
	WWWRedirect        *string `json:"www_redirect,omitempty"`
	WildcardEnabled    *bool   `json:"wildcard_enabled,omitempty"`
	VerificationMethod *string `json:"verification_method,omitempty"`
	CloudflareStrategy *string `json:"cloudflare_strategy,omitempty"`
	AllowDowntime      *bool   `json:"allow_downtime,omitempty"`
}

// UpdateDomainRequest is the entire PATCH /domains/{domain} body. The API keeps
// the settings it leaves out and refuses an empty one. A null www_redirect
// removes the www. subdomain. Every other domain setting is create-only.
type UpdateDomainRequest struct {
	VerificationMethod string          `json:"verification_method,omitempty"`
	WWWRedirect        *NullableString `json:"www_redirect,omitempty"`
	WildcardEnabled    *bool           `json:"wildcard_enabled,omitempty"`
}

// ---------------------------------------------------------------------
// Database Cluster
// ---------------------------------------------------------------------

type DatabaseClusterData struct {
	ID         string                    `json:"id"`
	Type       string                    `json:"type"`
	Attributes DatabaseClusterAttributes `json:"attributes"`
}

type DatabaseClusterAttributes struct {
	Name   string `json:"name"`
	DBType string `json:"type"`
	// Version is the engine version, such as "8.4". Null when the API does
	// not report it.
	Version *string `json:"version"`
	Status  string  `json:"status"`
	Region  string  `json:"region"`
	// ClusterID is the dedicated cluster the database runs on; null on
	// shared infrastructure.
	ClusterID  *string             `json:"cluster_id"`
	Config     map[string]any      `json:"config"`
	Connection *DatabaseConnection `json:"connection"`
	CreatedAt  *string             `json:"created_at"`
}

type DatabaseConnection struct {
	Hostname string `json:"hostname"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	Driver   string `json:"driver"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type CreateDatabaseClusterRequest struct {
	Type string `json:"type"`
	// Version is required by the API for every current database type. The
	// retired identifiers that baked the version into the type (laravel_mysql_84
	// and friends) are still accepted for backwards compatibility and carry
	// their own version, which is why this is omitempty rather than mandatory.
	Version string `json:"version,omitempty"`
	Name    string `json:"name"`
	Region  string `json:"region"`
	// ClusterID is a string in the spec, not a number.
	ClusterID *string `json:"cluster_id,omitempty"`
	// Config is required by the API; it is sent even when empty.
	Config map[string]any `json:"config"`
	// CreateDefaultDatabase is omitted when unset so the API default applies.
	CreateDefaultDatabase *bool `json:"create_default_database,omitempty"`
}

// UpdateDatabaseClusterRequest is the entire PATCH body. config is required,
// so it is sent even when empty rather than dropped by omitempty.
type UpdateDatabaseClusterRequest struct {
	Config map[string]any `json:"config"`
}

// ---------------------------------------------------------------------
// Database (schema-level)
// ---------------------------------------------------------------------

type DatabaseData struct {
	ID         string             `json:"id"`
	Type       string             `json:"type"`
	Attributes DatabaseAttributes `json:"attributes"`
}

type DatabaseAttributes struct {
	Name      string  `json:"name"`
	Status    string  `json:"status"`
	CreatedAt *string `json:"created_at"`
}

type CreateDatabaseRequest struct {
	Name string `json:"name"`
}

// ---------------------------------------------------------------------
// Database user
// ---------------------------------------------------------------------

type DatabaseUserData struct {
	ID         string                 `json:"id"`
	Type       string                 `json:"type"`
	Attributes DatabaseUserAttributes `json:"attributes"`
	// Relationships is reported only for what the request includes:
	// include=databases is what lists the databases the user may access.
	Relationships DatabaseUserRelationships `json:"relationships"`
}

type DatabaseUserAttributes struct {
	Username string `json:"username"`
	// Type is read_write, read_only, or superuser for the cluster's own
	// user, which cannot be changed or deleted.
	Type      string  `json:"type"`
	Status    string  `json:"status"`
	CreatedAt *string `json:"created_at"`
	// Password is returned by the create response only.
	Password *string `json:"password"`
}

type DatabaseUserRelationships struct {
	Databases struct {
		Data []ResourceIdentifier `json:"data"`
	} `json:"databases"`
}

// DatabaseIDs returns the ids of the databases the user may access.
func (u DatabaseUserData) DatabaseIDs() []string {
	ids := make([]string, 0, len(u.Relationships.Databases.Data))
	for _, d := range u.Relationships.Databases.Data {
		ids = append(ids, d.ID)
	}
	return ids
}

type CreateDatabaseUserRequest struct {
	Username string `json:"username"`
	Type     string `json:"type"`
	// Databases is required, and an empty list grants access to none, so it
	// is never omitted.
	Databases []string `json:"databases"`
}

// UpdateDatabaseUserRequest replaces both fields: type and databases are each
// required on every update.
type UpdateDatabaseUserRequest struct {
	Type      string   `json:"type"`
	Databases []string `json:"databases"`
}

// ---------------------------------------------------------------------
// Cache
// ---------------------------------------------------------------------

type CacheData struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	Attributes CacheAttributes `json:"attributes"`
}

type CacheAttributes struct {
	Name      string `json:"name"`
	CacheType string `json:"type"`
	Status    string `json:"status"`
	Region    string `json:"region"`
	// ClusterID is the dedicated cluster the cache runs on; null on shared
	// infrastructure.
	ClusterID          *string          `json:"cluster_id"`
	Size               string           `json:"size"`
	AutoUpgradeEnabled bool             `json:"auto_upgrade_enabled"`
	IsPublic           bool             `json:"is_public"`
	EvictionPolicy     *string          `json:"eviction_policy"`
	UsesHibernation    bool             `json:"uses_hibernation"`
	HibernationTimeout *int64           `json:"hibernation_timeout"`
	Connection         *CacheConnection `json:"connection"`
	CreatedAt          *string          `json:"created_at"`
}

// CacheConnection is the cache's connection block. Every field is nullable:
// a cache that is still provisioning returns nulls, and the credentials are
// merged in conditionally. Pointers keep "not reported yet" distinguishable
// from an empty hostname or a zero port.
type CacheConnection struct {
	Hostname *string `json:"hostname"`
	Port     *int64  `json:"port"`
	Protocol *string `json:"protocol"`
	Username *string `json:"username"`
	Password *string `json:"password"`
}

// IsReady reports whether the API has populated the connection block. A cache
// created a moment ago is still provisioning and reports an empty connection.
func (c *CacheConnection) IsReady() bool {
	return c != nil && c.Hostname != nil && *c.Hostname != "" && c.Port != nil && *c.Port != 0
}

type CreateCacheRequest struct {
	Type               string  `json:"type"`
	Name               string  `json:"name"`
	Region             string  `json:"region"`
	Size               string  `json:"size"`
	AutoUpgradeEnabled bool    `json:"auto_upgrade_enabled"`
	IsPublic           bool    `json:"is_public"`
	EvictionPolicy     *string `json:"eviction_policy,omitempty"`
	// UsesHibernation is scale to zero. The API defaults it to false when it
	// is not sent, unlike the dashboard, which turns it on for Flex sizes.
	UsesHibernation *bool `json:"uses_hibernation,omitempty"`
	// HibernationTimeout is the idle minutes before the cache sleeps (1-60),
	// required when UsesHibernation is true.
	HibernationTimeout *int64 `json:"hibernation_timeout,omitempty"`
	// ClusterID picks the dedicated cluster for a cache type that runs on one.
	ClusterID *string `json:"cluster_id,omitempty"`
}

type UpdateCacheRequest struct {
	Name               *string `json:"name,omitempty"`
	Size               *string `json:"size,omitempty"`
	AutoUpgradeEnabled *bool   `json:"auto_upgrade_enabled,omitempty"`
	IsPublic           *bool   `json:"is_public,omitempty"`
	EvictionPolicy     *string `json:"eviction_policy,omitempty"`
	UsesHibernation    *bool   `json:"uses_hibernation,omitempty"`
	HibernationTimeout *int64  `json:"hibernation_timeout,omitempty"`
}

// ---------------------------------------------------------------------
// Object Storage Bucket
// ---------------------------------------------------------------------

type StorageBucketData struct {
	ID         string                  `json:"id"`
	Type       string                  `json:"type"`
	Attributes StorageBucketAttributes `json:"attributes"`
}

type StorageBucketAttributes struct {
	Name         string  `json:"name"`
	BucketType   string  `json:"type"`
	Status       string  `json:"status"`
	Visibility   string  `json:"visibility"`
	Jurisdiction string  `json:"jurisdiction"`
	LocationHint *string `json:"location_hint"`
	Endpoint     *string `json:"endpoint"`
	URL          *string `json:"url"`
	// AllowedOrigins is deprecated by the API (removed May 17, 2026) in
	// favour of CorsSettings.
	AllowedOrigins []string `json:"allowed_origins"`
	// CorsSettings is captured as raw JSON because the JSON:API response
	// shape for it is not stable; it is surfaced as a string attribute.
	CorsSettings json.RawMessage `json:"cors_settings"`
	CreatedAt    *string         `json:"created_at"`
}

// CorsSettings is the modern CORS configuration object accepted on bucket
// create/update, superseding the deprecated top-level allowed_origins field.
// The list fields are pointers, not plain slices, because the API merges a
// cors_settings body into what the bucket already has: a field that is absent
// is left alone, so an emptied list has to arrive as an explicit [] rather than
// being dropped by omitempty. With plain slices, clearing allowed_origins or
// expose_headers sent nothing and the old values stayed on the bucket.
type CorsSettings struct {
	AllowedOrigins *[]string `json:"allowed_origins,omitempty"`
	AllowedMethods *[]string `json:"allowed_methods,omitempty"`
	AllowedHeaders *[]string `json:"allowed_headers,omitempty"`
	ExposeHeaders  *[]string `json:"expose_headers,omitempty"`
	MaxAgeSeconds  *int      `json:"max_age_seconds,omitempty"`
}

type UpdateStorageBucketRequest struct {
	Name         *string       `json:"name,omitempty"`
	Visibility   *string       `json:"visibility,omitempty"`
	CorsSettings *CorsSettings `json:"cors_settings,omitempty"`
	// Deprecated: use CorsSettings. This is a live alias for
	// cors_settings.allowed_origins -- writing either updates both -- despite
	// having been announced for removal on May 17, 2026.
	//
	// A pointer for the same reason as the websocket application's
	// allowed_origins: an explicitly empty list is how the list is cleared.
	AllowedOrigins *[]string `json:"allowed_origins,omitempty"`
}

type CreateStorageBucketRequest struct {
	Name          string        `json:"name"`
	Visibility    string        `json:"visibility"`
	Jurisdiction  string        `json:"jurisdiction"`
	KeyName       string        `json:"key_name"`
	KeyPermission string        `json:"key_permission"`
	LocationHint  *string       `json:"location_hint,omitempty"`
	CorsSettings  *CorsSettings `json:"cors_settings,omitempty"`
	// Deprecated: use CorsSettings. Removed from the API May 17, 2026.
	AllowedOrigins []string `json:"allowed_origins,omitempty"`
}

// ---------------------------------------------------------------------
// Organization (read-only)
// ---------------------------------------------------------------------

type OrganizationData struct {
	ID         string                 `json:"id"`
	Type       string                 `json:"type"`
	Attributes OrganizationAttributes `json:"attributes"`
}

type OrganizationAttributes struct {
	Name string `json:"name"`
	Slug string `json:"slug"`
}

// ---------------------------------------------------------------------
// Background Process (Daemon)
// ---------------------------------------------------------------------

type BackgroundProcessData struct {
	ID         string                      `json:"id"`
	Type       string                      `json:"type"`
	Attributes BackgroundProcessAttributes `json:"attributes"`
	// Relationships carries the parent link, which is what makes import
	// work: the import id names this resource only.
	Relationships BackgroundProcessRelationships `json:"relationships"`
}

type BackgroundProcessAttributes struct {
	ProcessType string  `json:"type"`
	Processes   int     `json:"processes"`
	Command     *string `json:"command"`
	// Config is the object that was sent, but an empty one comes back as []
	// (a PHP empty array), so it is captured as raw JSON to tolerate both.
	Config            json.RawMessage `json:"config"`
	StrategyType      string          `json:"strategy_type"`
	StrategyThreshold *int            `json:"strategy_threshold"`
	CreatedAt         *string         `json:"created_at"`
}

type CreateBackgroundProcessRequest struct {
	Type      string         `json:"type"`
	Processes int            `json:"processes"`
	Command   *string        `json:"command,omitempty"`
	Config    map[string]any `json:"config,omitempty"`
}

type UpdateBackgroundProcessRequest struct {
	Type      *string        `json:"type,omitempty"`
	Processes *int           `json:"processes,omitempty"`
	Command   *string        `json:"command,omitempty"`
	Config    map[string]any `json:"config,omitempty"`
}

// ---------------------------------------------------------------------
// WebSocket Server (Cluster)
// ---------------------------------------------------------------------

type WebsocketServerData struct {
	ID         string                    `json:"id"`
	Type       string                    `json:"type"`
	Attributes WebsocketServerAttributes `json:"attributes"`
}

type WebsocketServerAttributes struct {
	Name                           string  `json:"name"`
	ServerType                     string  `json:"type"`
	Region                         string  `json:"region"`
	Status                         string  `json:"status"`
	MaxConnections                 int     `json:"max_connections"`
	ConnectionDistributionStrategy string  `json:"connection_distribution_strategy"`
	Hostname                       string  `json:"hostname"`
	CreatedAt                      *string `json:"created_at"`
}

type CreateWebsocketServerRequest struct {
	Name           string `json:"name"`
	Type           string `json:"type"`
	Region         string `json:"region"`
	MaxConnections int    `json:"max_connections"`
}

type UpdateWebsocketServerRequest struct {
	Name           *string `json:"name,omitempty"`
	MaxConnections *int    `json:"max_connections,omitempty"`
}

// ---------------------------------------------------------------------
// WebSocket Application
// ---------------------------------------------------------------------

type WebsocketApplicationData struct {
	ID         string                         `json:"id"`
	Type       string                         `json:"type"`
	Attributes WebsocketApplicationAttributes `json:"attributes"`
}

type WebsocketApplicationAttributes struct {
	Name            string   `json:"name"`
	AppID           string   `json:"app_id"`
	AllowedOrigins  []string `json:"allowed_origins"`
	PingInterval    int      `json:"ping_interval"`
	ActivityTimeout int      `json:"activity_timeout"`
	MaxMessageSize  int      `json:"max_message_size"`
	MaxConnections  int      `json:"max_connections"`
	Key             string   `json:"key"`
	Secret          string   `json:"secret"`
	CreatedAt       *string  `json:"created_at"`
}

type CreateWebsocketApplicationRequest struct {
	Name            string   `json:"name"`
	AllowedOrigins  []string `json:"allowed_origins,omitempty"`
	PingInterval    *int     `json:"ping_interval,omitempty"`
	ActivityTimeout *int     `json:"activity_timeout,omitempty"`
}

type UpdateWebsocketApplicationRequest struct {
	Name *string `json:"name,omitempty"`
	// AllowedOrigins is a pointer to a slice, not a plain slice, because an
	// empty array is how origins are cleared. With `[]string` + omitempty an
	// empty list marshals to nothing, the field is dropped from the body, and
	// the API keeps the previous origins -- so clearing them was impossible.
	// A nil pointer omits the field; a pointer to an empty slice sends [].
	AllowedOrigins  *[]string `json:"allowed_origins,omitempty"`
	PingInterval    *int      `json:"ping_interval,omitempty"`
	ActivityTimeout *int      `json:"activity_timeout,omitempty"`
}

// ---------------------------------------------------------------------
// Storage Bucket Key
// ---------------------------------------------------------------------

type StorageBucketKeyData struct {
	ID         string                     `json:"id"`
	Type       string                     `json:"type"`
	Attributes StorageBucketKeyAttributes `json:"attributes"`
}

type StorageBucketKeyAttributes struct {
	Name       string `json:"name"`
	Permission string `json:"permission"`
	// Both credentials are nullable: the API returns them on create but may
	// answer null on a later read, so they are pointers to keep "absent"
	// distinguishable from "empty". Decoding them as plain strings would turn a
	// null into "" and overwrite the stored secret on the first refresh.
	AccessKeyID     *string `json:"access_key_id"`
	AccessKeySecret *string `json:"access_key_secret"`
	CreatedAt       *string `json:"created_at"`
}

type CreateStorageBucketKeyRequest struct {
	Name       string `json:"name"`
	Permission string `json:"permission"`
}

type UpdateStorageBucketKeyRequest struct {
	Name string `json:"name"`
}

// ---------------------------------------------------------------------
// Environment Variables
// ---------------------------------------------------------------------

type EnvironmentVariable struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type AddEnvironmentVariablesRequest struct {
	Method    string                `json:"method"`
	Variables []EnvironmentVariable `json:"variables"`
}

// ---------------------------------------------------------------------
// Deployment
// ---------------------------------------------------------------------

type DeploymentData struct {
	ID         string               `json:"id"`
	Type       string               `json:"type"`
	Attributes DeploymentAttributes `json:"attributes"`
	// Relationships carries the parent link, which is what makes import
	// work: the import id names this resource only.
	Relationships DeploymentRelationships `json:"relationships"`
}

type DeploymentAttributes struct {
	Status          string  `json:"status"`
	BranchName      string  `json:"branch_name"`
	CommitHash      string  `json:"commit_hash"`
	CommitMessage   string  `json:"commit_message"`
	CommitAuthor    string  `json:"commit_author"`
	FailureReason   *string `json:"failure_reason"`
	PHPMajorVersion string  `json:"php_major_version"`
	BuildCommand    string  `json:"build_command"`
	NodeVersion     string  `json:"node_version"`
	UsesOctane      bool    `json:"uses_octane"`
	StartedAt       *string `json:"started_at"`
	FinishedAt      *string `json:"finished_at"`
}

// QueuedDeploymentType is the JSON:API type of a queued deployment.
const QueuedDeploymentType = "queuedDeployments"

// QueuedDeploymentData is a deployment requested while the environment's
// resources were still provisioning. Cloud promotes it into a real deployment
// once they are ready.
type QueuedDeploymentData struct {
	ID            string                        `json:"id"`
	Type          string                        `json:"type"`
	Attributes    QueuedDeploymentAttributes    `json:"attributes"`
	Relationships QueuedDeploymentRelationships `json:"relationships"`
}

type QueuedDeploymentAttributes struct {
	// Status is pending while it waits, promoted once it started a
	// deployment, failed or expired when it could not, and cancelled when a
	// newer request replaced it.
	Status        string  `json:"status"`
	FailureReason *string `json:"failure_reason"`
}

// QueuedDeploymentRelationships are the relationships on a queued deployment.
// Deployment is the deployment it started, or for a failed or expired one the
// failed deployment recorded in its place.
type QueuedDeploymentRelationships struct {
	Environment Relationship `json:"environment"`
	Deployment  Relationship `json:"deployment"`
}

// ---------------------------------------------------------------------
// Database Snapshot
// ---------------------------------------------------------------------

type DatabaseSnapshotData struct {
	ID         string                     `json:"id"`
	Type       string                     `json:"type"`
	Attributes DatabaseSnapshotAttributes `json:"attributes"`
	// Relationships carries the parent link, which is what makes import
	// work: the import id names this resource only.
	Relationships DatabaseSnapshotRelationships `json:"relationships"`
}

type DatabaseSnapshotAttributes struct {
	// Name is nullable in the spec: snapshots the platform creates on a
	// schedule have none. A plain string would collapse null to "" and, since
	// name forces replacement, make an imported scheduled snapshot look like
	// it needed recreating.
	Name         *string `json:"name"`
	Description  *string `json:"description"`
	SnapshotType string  `json:"type"`
	Status       string  `json:"status"`
	StorageBytes *int64  `json:"storage_bytes"`
	PITREnabled  bool    `json:"pitr_enabled"`
	PITREndsAt   *string `json:"pitr_ends_at"`
	CompletedAt  *string `json:"completed_at"`
	CreatedAt    *string `json:"created_at"`
}

type CreateDatabaseSnapshotRequest struct {
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
}

// ---------------------------------------------------------------------
// Command
// ---------------------------------------------------------------------

type CommandData struct {
	ID         string            `json:"id"`
	Type       string            `json:"type"`
	Attributes CommandAttributes `json:"attributes"`
	// Relationships carries the parent link, which is what makes import
	// work: the import id names this resource only.
	Relationships CommandRelationships `json:"relationships"`
}

type CommandAttributes struct {
	Command       string  `json:"command"`
	Output        *string `json:"output"`
	Status        string  `json:"status"`
	ExitCode      *int    `json:"exit_code"`
	FailureReason *string `json:"failure_reason"`
	StartedAt     *string `json:"started_at"`
	FinishedAt    *string `json:"finished_at"`
	CreatedAt     *string `json:"created_at"`
}

type CreateCommandRequest struct {
	Command string `json:"command"`
}

// ---------------------------------------------------------------------
// Database Restore
// ---------------------------------------------------------------------

type CreateDatabaseRestoreRequest struct {
	Name               string  `json:"name"`
	RestoreTime        *string `json:"restore_time,omitempty"`
	DatabaseSnapshotID *string `json:"database_snapshot_id,omitempty"`
}

// ---------------------------------------------------------------------
// Region (read-only)
// ---------------------------------------------------------------------

type RegionInfo struct {
	// The API names this property "region", not "name". Decoding it as "name"
	// left the identifier empty, and an empty region is rejected on create.
	Name string `json:"region"`
	// Label is a human-readable name, e.g. "US East (Ohio)".
	Label string `json:"label"`
	// Flag is a country identifier such as "us" or "germany", not an emoji.
	Flag string `json:"flag"`
}

// ---------------------------------------------------------------------
// IP Addresses (read-only)
// ---------------------------------------------------------------------

// IPAddressesResponse is the GET /ip payload. Unlike every other route this is
// not a JSON:API document and has no "data" envelope: it is a bare object keyed
// by region, each holding that region's egress addresses.
//
//	{"us-east-1": {"ipv4": ["3.1.2.3"], "ipv6": ["2600:1f16::/56"]}, ...}
type IPAddressesResponse map[string]RegionIPAddresses

type RegionIPAddresses struct {
	IPv4 []string `json:"ipv4"`
	IPv6 []string `json:"ipv6"`
}

// ---------------------------------------------------------------------
// Dedicated Cluster (read-only)
// ---------------------------------------------------------------------

type DedicatedClusterData struct {
	ID         string                     `json:"id"`
	Type       string                     `json:"type"`
	Attributes DedicatedClusterAttributes `json:"attributes"`
}

type DedicatedClusterAttributes struct {
	Name        string  `json:"name"`
	Region      string  `json:"region"`
	ClusterType string  `json:"type"`
	TenancyType string  `json:"tenancy_type"`
	Status      string  `json:"status"`
	CreatedAt   *string `json:"created_at"`
}

// ---------------------------------------------------------------------
// Data source response types (non-JSON:API)
// ---------------------------------------------------------------------

// InstanceSizesResponse is the GET /instances/sizes payload. The spec requires
// BOTH classes; modelling only "general" silently dropped every managed-queue
// size from the data source.
type InstanceSizesResponse struct {
	Data struct {
		General      []InstanceSizeInfo `json:"general"`
		ManagedQueue []InstanceSizeInfo `json:"managed_queue"`
	} `json:"data"`
}

type InstanceSizeInfo struct {
	Name         string `json:"name"`
	Label        string `json:"label"`
	Description  string `json:"description"`
	CPUType      string `json:"cpu_type"`
	ComputeClass string `json:"compute_class"`
	// CPUCount is a float because managed-queue sizes express fractional
	// vCPUs (the spec types it "integer" for general and "number" for
	// managed_queue); an int here fails to unmarshal e.g. 0.5.
	CPUCount  float64 `json:"cpu_count"`
	MemoryMiB int     `json:"memory_mib"`
}

type DatabaseTypesResponse struct {
	Data []DatabaseTypeInfo `json:"data"`
}

type DatabaseTypeInfo struct {
	Type string `json:"type"`
	// Versions lists the engine versions accepted alongside this type. It is
	// required in the response and is what a caller needs to populate the
	// required `version` field when creating a cluster.
	Versions     []string         `json:"versions"`
	Label        string           `json:"label"`
	Regions      []string         `json:"regions"`
	ConfigSchema []map[string]any `json:"config_schema"`
	Sizes        []string         `json:"-"` // extracted from config_schema after unmarshalling
}

type CacheTypesResponse struct {
	Data []CacheTypeInfo `json:"data"`
}

type CacheTypeInfo struct {
	Type                   string          `json:"type"`
	Label                  string          `json:"label"`
	Regions                []string        `json:"regions"`
	Sizes                  []CacheSizeInfo `json:"sizes"`
	SupportsAutoUpgrade    bool            `json:"supports_auto_upgrade"`
	SupportsEvictionPolicy bool            `json:"supports_eviction_policy"`
	SupportsHibernation    bool            `json:"supports_hibernation"`
}

type CacheSizeInfo struct {
	Value               string `json:"value"`
	Label               string `json:"label"`
	SupportsHibernation bool   `json:"supports_hibernation"`
}

// QueueStatusValue holds the managed-queue status. The public spec types it as
// a string enum, but the value is decoded defensively: a JSON string is
// unquoted (storing it raw put literal quote characters into Terraform state),
// while any other shape is preserved verbatim so that an API that returns, say,
// a status object does not break the entire instance read.
type QueueStatusValue struct {
	// Value is the status as a bare string, or the compact JSON encoding of
	// whatever non-string payload arrived. It is empty when absent or null.
	Value string
}

func (q *QueueStatusValue) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || string(b) == "null" {
		q.Value = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		q.Value = s
		return nil
	}
	q.Value = string(b)
	return nil
}

func (q QueueStatusValue) MarshalJSON() ([]byte, error) {
	if q.Value == "" {
		return []byte("null"), nil
	}
	return json.Marshal(q.Value)
}

// IsZero reports whether no queue status was returned.
func (q QueueStatusValue) IsZero() bool { return q.Value == "" }

// ---------------------------------------------------------------------
// Edge Network
// ---------------------------------------------------------------------

type EdgeNetworkData struct {
	ID         string                `json:"id"`
	Type       string                `json:"type"`
	Attributes EdgeNetworkAttributes `json:"attributes"`
}

type EdgeNetworkAttributes struct {
	Name        string  `json:"name"`
	Domain      string  `json:"domain"`
	TenancyType string  `json:"tenancy_type"`
	Status      string  `json:"status"`
	CreatedAt   *string `json:"created_at"`
}

// ---------------------------------------------------------------------
// JSON:API relationships
// ---------------------------------------------------------------------

// Relationship is a JSON:API to-one relationship. It is how a resource's
// parent is discovered on import, where the parent id is not in the import
// string and cannot be inferred from anything else in state.
type Relationship struct {
	Data *ResourceIdentifier `json:"data"`
	// Reported is whether the API sent the data member, which it does for a
	// requested include. A null one then means nothing is related, whereas a
	// relationship left out says nothing either way.
	Reported bool `json:"-"`
}

// UnmarshalJSON records whether the data member was sent, which a nil Data
// alone cannot tell.
func (r *Relationship) UnmarshalJSON(b []byte) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(b, &members); err != nil {
		return err
	}
	*r = Relationship{}
	data, ok := members["data"]
	if !ok {
		return nil
	}
	r.Reported = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	var id ResourceIdentifier
	if err := json.Unmarshal(data, &id); err != nil {
		return err
	}
	r.Data = &id
	return nil
}

// ResourceIdentifier is a JSON:API resource identifier object.
type ResourceIdentifier struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// ID returns the related resource's id, or "" when the relationship is absent
// or explicitly null.
func (r Relationship) RelatedID() string {
	if r.Data == nil {
		return ""
	}
	return r.Data.ID
}

// InstanceRelationships are the relationships on an instance resource object.
type InstanceRelationships struct {
	Environment Relationship `json:"environment"`
}

// ApplicationRelationships are the relationships on an application resource
// object.
type ApplicationRelationships struct {
	// DefaultEnvironment is the environment the application was created with,
	// unless another was made the default since. The API refuses to delete it.
	DefaultEnvironment Relationship `json:"defaultEnvironment"`
}

// EnvironmentRelationships are the relationships on an environment resource
// object.
type EnvironmentRelationships struct {
	Application Relationship `json:"application"`
	Branch      Relationship `json:"branch"`
	// The attachments are pointers so that "not included in the response"
	// (nil) stays apart from "included and detached" (data: null).
	Database             *Relationship `json:"database,omitempty"`
	Cache                *Relationship `json:"cache,omitempty"`
	WebsocketApplication *Relationship `json:"websocketApplication,omitempty"`
	BucketKeys           *BucketKeys   `json:"bucketKeys,omitempty"`
	// PrimaryDomain is requested only by GetPrimaryDomain.
	PrimaryDomain *Relationship `json:"primaryDomain,omitempty"`
}

// BucketKeys lists the bucket access keys attached to an environment, in no
// defined order. The API leaves out the keys the token may not view, and lists
// a key once even when it is attached under several disks.
type BucketKeys struct {
	Data []BucketKeyIdentifier `json:"data"`
}

// UnmarshalJSON also accepts the list as an object with numeric keys, such as
// {"0": a, "2": b}, which the API sends when a key is attached under several
// disks.
func (k *BucketKeys) UnmarshalJSON(raw []byte) error {
	var doc struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	k.Data = nil
	if len(doc.Data) == 0 {
		return nil
	}
	if doc.Data[0] != '{' {
		return json.Unmarshal(doc.Data, &k.Data)
	}
	var byIndex map[int]BucketKeyIdentifier
	if err := json.Unmarshal(doc.Data, &byIndex); err != nil {
		return err
	}
	k.Data = make([]BucketKeyIdentifier, 0, len(byIndex))
	for _, i := range slices.Sorted(maps.Keys(byIndex)) {
		k.Data = append(k.Data, byIndex[i])
	}
	return nil
}

// Reported says whether the response carries the list.
func (k *BucketKeys) Reported() bool { return k != nil && k.Data != nil }

// BucketKeyIdentifier is one attached key and how it is attached.
type BucketKeyIdentifier struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Meta struct {
		Disk          string `json:"disk"`
		IsDefaultDisk bool   `json:"is_default_disk"`
	} `json:"meta"`
}

// DatabaseSnapshotRelationships are the relationships on a database snapshot.
// The spec names this "database": a cluster is the `databases` resource, as
// the create route /databases/clusters/{database}/snapshots shows, so this
// carries the cluster id.
type DatabaseSnapshotRelationships struct {
	Database Relationship `json:"database"`
}

// CommandRelationships are the relationships on a command resource object.
type CommandRelationships struct {
	Environment Relationship `json:"environment"`
}

// DeploymentRelationships are the relationships on a deployment resource
// object.
type DeploymentRelationships struct {
	Environment Relationship `json:"environment"`
}

// DomainRelationships are the relationships on a domain resource object.
type DomainRelationships struct {
	Environment Relationship `json:"environment"`
}

// BackgroundProcessRelationships are the relationships on a background process.
type BackgroundProcessRelationships struct {
	Instance Relationship `json:"instance"`
}

// ---------------------------------------------------------------------
// WebSocket server types, database presets and Resend (read-only)
// ---------------------------------------------------------------------

// WebsocketServerType is one entry of GET /websocket-servers/types, a flat
// {"data": [...]} document with no paginator.
type WebsocketServerType struct {
	Type           string                    `json:"type"`
	Label          string                    `json:"label"`
	Available      bool                      `json:"available"`
	Regions        []string                  `json:"regions"`
	MaxConnections []WebsocketConnectionTier `json:"max_connections"`
}

// WebsocketConnectionTier is a max_connections value a server can be given.
// Available says whether the organization's plan includes it.
type WebsocketConnectionTier struct {
	Value     int64  `json:"value"`
	Label     string `json:"label"`
	Available bool   `json:"available"`
}

// DatabasePreset is one entry of GET /databases/presets. Config is a free-form
// object whose keys depend on the database type; it can be sent as the
// cluster's config.
type DatabasePreset struct {
	Key    string          `json:"key"`
	Label  string          `json:"label"`
	Config json.RawMessage `json:"config"`
}

type ResendDomainData struct {
	ID         string                 `json:"id"`
	Type       string                 `json:"type"`
	Attributes ResendDomainAttributes `json:"attributes"`
}

type ResendDomainAttributes struct {
	Name           string               `json:"name"`
	Region         string               `json:"region"`
	Status         string               `json:"status"`
	Records        []ResendDomainRecord `json:"records"`
	LastVerifiedAt *string              `json:"last_verified_at"`
	CreatedAt      *string              `json:"created_at"`
}

// ResendDomainRecord is a DNS record a sending domain needs. TTL is a string
// ("Auto"), and only MX records carry a priority.
type ResendDomainRecord struct {
	Record   string `json:"record"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	TTL      string `json:"ttl"`
	Status   string `json:"status"`
	Value    string `json:"value"`
	Priority *int64 `json:"priority"`
}

// ReusableResendKey is one entry of GET /environments/{id}/resend/keys: a
// sending key from another environment, and how many environments use it.
type ReusableResendKey struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	EnvironmentCount int64  `json:"environment_count"`
}
