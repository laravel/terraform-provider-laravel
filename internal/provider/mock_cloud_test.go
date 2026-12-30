package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// fakeCloud is an in-memory stand-in for the Laravel Cloud API. It implements
// exactly the application + environment endpoints the provider calls during a
// plan/apply cycle, backed by maps, so plan-check tests can drive a real
// terraform plan/apply without a token or network access.
//
// It is deliberately faithful to the real API's observable behavior where that
// behavior matters to the provider:
//   - PATCH /environments/{id} with php_version "8.4:1" makes a later GET report
//     php_major_version "8.4" (the major:minor -> major transform).
//   - Empty-string build_command/deploy_command on PATCH are coalesced to null,
//     modeling an API that treats clearing an optional text field as unsetting
//     it. The provider sends "" for these unset-but-computed fields on create;
//     without this coalescing a spurious "" -> null diff would appear on the
//     next refresh. If the real API instead echoes "", that is a provider bug
//     worth surfacing — this mock assumes the common "empty clears" semantics.
type fakeCloud struct {
	mu      sync.Mutex
	seq     int
	apps    map[string]*client.ApplicationData
	envs    map[string]*client.EnvironmentData
	appEnvs map[string][]string // application ID -> environment IDs
	// appUpdates records every PATCH /applications body, in order, so tests
	// can assert on what the provider sent rather than only on its result.
	appUpdates []client.UpdateApplicationRequest
	// appCreates records every POST /applications body.
	appCreates []client.CreateApplicationRequest
	// repositories holds every repository an application was created from or
	// moved to, by fakeRepositoryKey. A repository outlives its applications,
	// so a starter kit can never create it again.
	repositories map[string]bool
	// bucketKeys is the bucket keys attached to each environment, as sent.
	bucketKeys map[string][]client.FilesystemKeyAttachment
	// envUpdates does the same for PATCH /environments.
	envUpdates []client.UpdateEnvironmentRequest
	// envUpdateBodies holds the same bodies as sent, where an explicit null is
	// still distinguishable from an omitted field.
	envUpdateBodies []map[string]any
	// failEnvUpdates makes that many of the next PATCH /environments calls
	// fail with a 500, to model a follow-up update that does not land.
	failEnvUpdates int
	// failVanityDomains does the same for PUT /environments/{id}/vanity-domain,
	// and failEnvDeletes for DELETE /environments/{id}.
	failVanityDomains int
	failEnvDeletes    int
	// limitVanityDomains makes the API take one vanity domain per environment
	// and refuse any request after it, as the real one does for 30 minutes.
	// vanityDomainsSet holds the environments that had theirs. One not in it
	// has a generated vanity domain, which Laravel Cloud may replace.
	limitVanityDomains bool
	vanityDomainsSet   map[string]bool
	// promoteOnUpdate makes an environment its application's default when an
	// update to it lands.
	promoteOnUpdate bool
	// attachments holds each environment's attached database, cache and
	// WebSocket application by relationship name, reported only when the GET
	// asks for them with include, as the API does.
	attachments map[string]map[string]string
	// primaryDomains holds the primary domain of each environment that has
	// one, by environment ID; see mock_primary_domain_test.go.
	// primaryDomainWrites counts the calls that set or clear one, and
	// hidePrimaryDomain leaves it out of responses.
	primaryDomains      map[string]string
	primaryDomainWrites int
	hidePrimaryDomain   bool
	// cannotHibernate marks environments whose app instance has a size that
	// cannot hibernate (a Pro size), by environment ID.
	cannotHibernate map[string]bool
	// postDeploy is whether the organization has post-deploy commands. Without
	// them the API ignores post_deploy_command and never reports it.
	postDeploy bool
	// basicAuthPasswords holds the HTTP basic authentication password of each
	// environment that uses it, by environment ID, and noBasicAuth is whether
	// the organization's plan lacks it.
	basicAuthPasswords map[string]string
	noBasicAuth        bool
	// hideUsesFlags leaves uses_vanity_domain, uses_purge_edge_cache_on_deploy,
	// uses_read_only_build_token and uses_http_basic_auth out of environment
	// responses, as the API did before it reported them.
	hideUsesFlags bool
	// hideCreateOnly leaves out the cluster and edge network of an
	// environment, the cluster of a cache or database cluster and the version
	// of the latter, as the API did before it reported them.
	hideCreateOnly bool
	// byoiam is whether the organization has bring your own IAM role, which
	// an environment's AWS role needs.
	byoiam bool
	// startRoles is the AWS role each environment start deployed with, since
	// a deployment keeps the role it starts with.
	startRoles []string
	// starts records the environment as it was at each start of one.
	starts []client.EnvironmentAttributes

	// Generic JSON:API store used by every resource other than applications
	// and environments (which have bespoke handlers above). Keyed by
	// type name -> object ID -> attributes. See mock_generic_test.go.
	objects  map[string]map[string]map[string]any
	children map[string][]string // "<parentKey>" -> ordered child object IDs
	// parents maps "<typeName>" -> child ID -> parent ID, so responses can
	// carry the JSON:API relationship the real API reports.
	parents map[string]map[string]string
	// patches records every PATCH body the generic engine received, by type,
	// so tests can assert on what the provider sent.
	patches map[string][]map[string]any
	// restoredSharingID holds restored Serverless Postgres clusters. The API
	// lists each under the ID of the cluster it was restored from and answers
	// requests for that ID with the source, so they are kept out of objects.
	restoredSharingID []listedObject
	// listReversed makes the generic lists return their items in reverse, as
	// an API with no guaranteed order may. Set it with mu held.
	listReversed bool

	// vars holds environment variables as the API does: environment ID -> key
	// -> value. Modelled as an upsert store rather than a whole-set replace,
	// because that is what the separate /variables/delete route implies.
	vars map[string]map[string]string
	// varOrder is the order an environment's variables were added in. Like the
	// real API, "set" keeps an existing key in place and adds new keys at the
	// end in the order they were sent, and a read resolves each ${NAME} only
	// to a variable above it. Keys a test puts in vars directly come last.
	varOrder map[string][]string
	// varRequests holds the keys of each "set" request, in the order sent.
	varRequests [][]string
	// hideVariables makes environment responses leave out
	// environment_variables, as the API does for a token without the "View
	// environment variables" permission.
	hideVariables bool

	// secrets models the organization secrets API; see mock_secrets_test.go.
	secrets *fakeSecrets

	// busy counts, per database cluster or WebSocket server, how many more
	// requests that change it are refused as busy -- see
	// mock_resources_test.go.
	busy map[string]int

	// refuseQueueActions makes that many of the next managed queue actions
	// (pause, resume, make the default) fail with an error that is not
	// "busy", so the provider does not wait it out. See mock_resources_test.go.
	refuseQueueActions int

	// forbidDeletes makes that many of the next deletes of a type, keyed by
	// its typeName, fail with a 403, as for a token without the permission.
	// The API authorizes a request before it validates it, so this comes
	// before any refusal of the type's own.
	forbidDeletes map[string]int

	// refuseBucketKeyDeletes makes that many of the next bucket key deletes
	// fail, as the API refuses to delete a key an environment uses.
	refuseBucketKeyDeletes int

	// queueTimeoutsNotEntitled makes the API drop a managed queue's
	// visibility_timeout and shutdown_timeout and keep its own, as it did for
	// an organization without the advanced managed queues entitlement before
	// it rejected them. It exercises the provider's after-the-fact check.
	queueTimeoutsNotEntitled bool

	// refuseApplicationReads makes GET /applications/{id} answer 403, as for a
	// token that cannot view the application.
	refuseApplicationReads bool

	// failQueuedDeploymentReads makes that many of the next queued deployment
	// reads answer 500. See mock_deployments_test.go.
	failQueuedDeploymentReads int

	// queueDeployments is how many of the next deployment requests the API
	// queues, as it does while the environment's resources are provisioning;
	// queued holds those queued deployments. See mock_deployments_test.go.
	queueDeployments int
	queued           map[string]*fakeQueuedDeployment

	// refuseDeployments is how many of the next deployment requests the API
	// refuses. deployRequests records each environment as it was when a
	// deployment of it was requested, those refused included.
	refuseDeployments int
	deployRequests    []client.EnvironmentData

	// commandResult is what every command reports from its second read on.
	// Without one, commands stay pending. refuseCommand is the message the API
	// refuses commands with.
	commandResult map[string]any
	refuseCommand string

	// throttleReads and throttleWrites make that many of the next GETs, and
	// of the next writes, answer 429 as Laravel Cloud's rate limiter does.
	throttleReads, throttleWrites int
	// redirectWrites makes that many of the next writes answer a bare 302 to
	// the app root, as Laravel Cloud does when it renders an error, such as
	// a failure to reach the source control provider, as a redirect meant for
	// the dashboard.
	redirectWrites int
	// userAgents counts the User-Agent of every request, so tests can assert
	// on how the provider identifies itself.
	userAgents map[string]int
	// requests numbers every request, so each response carries its own
	// request ID, as Laravel Cloud's responses do.
	requests int

	// edgeRules models the rulesets of the dedicated edge network; see
	// mock_edge_network_rules_test.go.
	edgeRules *fakeEdgeRules
	// orgDomains models the organization domains and their DNS records; see
	// mock_organization_domains_test.go.
	orgDomains *fakeOrgDomains

	// subdomains models the subdomains added to them; see
	// mock_organization_subdomains_test.go.
	subdomains *fakeSubdomains
	// internalNetworkingWrites counts the internal networking writes by
	// method.
	internalNetworkingWrites map[string]int
	// errorMonitoringWrites lists the error monitoring writes, with their
	// bodies, and alwaysRedactedHeaders the headers every write keeps.
	errorMonitoringWrites []string
	alwaysRedactedHeaders []string
	// dropRedaction is an entry that the API leaves out of what it is sent.
	dropRedaction string
	// webhooks models the environments' webhooks; see
	// mock_webhook_endpoints_test.go.
	webhooks *fakeWebhooks

	// loseRepositories is how many of the next created applications Laravel
	// Cloud leaves with no repository, as it does when another application on
	// the same repository is deleted while they are created. The
	// create response still reports the repository; later reads do not.
	loseRepositories int
	// unsyncedBranches is how many of the next environment creates are
	// refused with the same 422 for an application that still has its
	// repository, as before Laravel Cloud's queued branch sync has run.
	unsyncedBranches int
}

// throttle wraps the fake's routes with Laravel Cloud's rate-limit responses
// while throttleReads or throttleWrites last, and with its redirect for an
// error while redirectWrites lasts. Every response carries a request ID.
func (f *fakeCloud) throttle(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		if f.userAgents == nil {
			f.userAgents = map[string]int{}
		}
		f.userAgents[r.UserAgent()]++
		f.requests++
		w.Header().Set("CF-Ray", fmt.Sprintf("%016x-TST", f.requests))
		read := r.Method == http.MethodGet && f.throttleReads > 0
		write := r.Method != http.MethodGet && f.throttleWrites > 0
		redirect := r.Method != http.MethodGet && !write && f.redirectWrites > 0
		if read {
			f.throttleReads--
		}
		if write {
			f.throttleWrites--
		}
		if redirect {
			f.redirectWrites--
		}
		f.mu.Unlock()
		switch {
		case read, write:
			w.Header().Set("Retry-After", "0")
			w.Header().Set("X-RateLimit-Limit", "120")
			w.Header().Set("X-RateLimit-Remaining", "0")
			writeError(w, http.StatusTooManyRequests, fmt.Errorf("Too Many Attempts."))
		case redirect:
			w.Header().Set("Location", "https://cloud.laravel.com")
			w.WriteHeader(http.StatusFound)
		default:
			next.ServeHTTP(w, r)
		}
	})
}

// newFakeCloud starts an httptest.Server backed by a fresh in-memory store and
// returns the store and the server's base URL. The server is closed on test
// cleanup.
func newFakeCloud(t *testing.T) (*fakeCloud, string) {
	t.Helper()

	f := &fakeCloud{
		apps:               map[string]*client.ApplicationData{},
		vanityDomainsSet:   map[string]bool{},
		basicAuthPasswords: map[string]string{},
		repositories:       map[string]bool{},
		envs:               map[string]*client.EnvironmentData{},
		appEnvs:            map[string][]string{},
		objects:            map[string]map[string]map[string]any{},
		children:           map[string][]string{},
		parents:            map[string]map[string]string{},
		vars:               map[string]map[string]string{},
		varOrder:           map[string][]string{},
		secrets:            newFakeSecrets(),

		busy:          map[string]int{},
		queued:        map[string]*fakeQueuedDeployment{},
		forbidDeletes: map[string]int{},

		primaryDomains: map[string]string{},
	}

	// The fake answers busy for a request or two, not twenty minutes, so the
	// provider need not wait between retries.
	interval := databaseBusyInterval
	databaseBusyInterval = time.Millisecond
	t.Cleanup(func() { databaseBusyInterval = interval })
	queuedInterval := queuedDeploymentPollInterval
	queuedDeploymentPollInterval = time.Millisecond
	t.Cleanup(func() { queuedDeploymentPollInterval = queuedInterval })
	commandInterval := commandPollInterval
	commandPollInterval = time.Millisecond
	t.Cleanup(func() { commandPollInterval = commandInterval })
	wsInterval := websocketBusyInterval
	websocketBusyInterval = time.Millisecond
	t.Cleanup(func() { websocketBusyInterval = wsInterval })
	envInterval := environmentBusyInterval
	environmentBusyInterval = time.Millisecond
	t.Cleanup(func() { environmentBusyInterval = envInterval })
	startInterval := environmentStartInterval
	environmentStartInterval = time.Millisecond
	t.Cleanup(func() { environmentStartInterval = startInterval })
	verifyInterval := domainVerifyInterval
	domainVerifyInterval = time.Millisecond
	t.Cleanup(func() { domainVerifyInterval = verifyInterval })
	bucketInterval := bucketBusyInterval
	bucketBusyInterval = time.Millisecond
	t.Cleanup(func() { bucketBusyInterval = bucketInterval })
	queueInterval := queueAvailableInterval
	queueAvailableInterval = time.Millisecond
	t.Cleanup(func() { queueAvailableInterval = queueInterval })
	branchInterval := branchUnavailableInterval
	branchUnavailableInterval = time.Millisecond
	t.Cleanup(func() { branchUnavailableInterval = branchInterval })
	cacheInterval := cacheBusyInterval
	cacheBusyInterval = time.Millisecond
	t.Cleanup(func() { cacheBusyInterval = cacheInterval })
	edgeRuleInterval := edgeRuleBusyInterval
	edgeRuleBusyInterval = time.Millisecond
	t.Cleanup(func() { edgeRuleBusyInterval = edgeRuleInterval })

	mux := http.NewServeMux()
	// Applications
	mux.HandleFunc("GET /applications", f.listApplications)
	mux.HandleFunc("POST /applications", f.createApplication)
	mux.HandleFunc("GET /applications/{id}", f.getApplication)
	mux.HandleFunc("PATCH /applications/{id}", f.updateApplication)
	mux.HandleFunc("DELETE /applications/{id}", f.deleteApplication)
	// Environments
	mux.HandleFunc("GET /applications/{id}/environments", f.listEnvironments)
	mux.HandleFunc("POST /applications/{id}/environments", f.createEnvironment)
	mux.HandleFunc("GET /environments/{id}", f.getEnvironment)
	mux.HandleFunc("PATCH /environments/{id}", f.updateEnvironment)
	mux.HandleFunc("PUT /environments/{id}/vanity-domain", f.setVanityDomain)
	mux.HandleFunc("DELETE /environments/{id}", f.deleteEnvironment)
	mux.HandleFunc("POST /environments/{id}/start", f.startEnvironment)
	mux.HandleFunc("POST /environments/{id}/stop", f.stopEnvironment)
	mux.HandleFunc("GET /queued-deployments/{id}", f.getQueuedDeployment)

	// All other resources are served by the generic JSON:API engine.
	f.registerGenericResources(mux)
	f.registerSecretRoutes(mux)
	f.registerDatabaseUserRoutes(mux)
	f.registerEnvironmentExtraRoutes(mux)
	f.registerEdgeNetworkRuleRoutes(mux)
	f.registerInternalNetworkingRoutes(mux)
	f.registerErrorMonitoringRoutes(mux)
	f.registerPrimaryDomainRoutes(mux)
	f.registerOrganizationDomainRoutes(mux)
	f.registerOrganizationSubdomainRoutes(mux)
	f.registerWebhookEndpointRoutes(mux)

	// Pacing would only slow the fake down; TestRateLimitedReadsPlan covers
	// what the provider does when Laravel Cloud's limits are reached.
	disablePacing(t)

	srv := httptest.NewServer(f.throttle(mux))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

// ---------------------------------------------------------------------------
// Application handlers
// ---------------------------------------------------------------------------

// fakeStarterKits are the starter kits the fake creates applications from.
// Like the real API, it answers any other value with a 422.
var fakeStarterKits = map[string]bool{
	"laravel": true, "laravel-react": true, "laravel-vue": true, "laravel-livewire": true,
	"laravel-svelte": true, "laravel-rust": true, "laravel-go": true, "nextjs": true, "nuxt": true,
	"express": true, "go": true, "django": true, "fastapi": true, "rails": true, "astro": true,
	"agent-kit": true,
}

// fakeSourceControlProviders are the source control providers the fake looks
// repositories up on. Like the real API, it answers any other value with a 422.
var fakeSourceControlProviders = map[string]bool{
	"github": true, "github_enterprise": true, "gitlab": true, "gitlab_self_hosted": true, "bitbucket": true,
}

// refuseSourceControlProvider answers the 422 the real API sends for a source
// control provider it does not know, and reports whether it did.
func refuseSourceControlProvider(w http.ResponseWriter, provider *string) bool {
	if provider == nil || fakeSourceControlProviders[*provider] {
		return false
	}
	writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("The selected source control provider type is invalid."))
	return true
}

// fakeRepositoryKey identifies a repository: the same name on another source
// control provider is another repository, and names ignore case.
func fakeRepositoryKey(provider, fullName string) string {
	return provider + ":" + strings.ToLower(fullName)
}

// fakeCreateProvider is the source control provider a create looks its
// repository up on; the fake's default is GitHub.
func fakeCreateProvider(req client.CreateApplicationRequest) string {
	if req.SourceControlProviderType != nil {
		return *req.SourceControlProviderType
	}
	return "github"
}

// fakeGoServicesRepository is a Go module with two main packages, so the fake,
// like the real API, cannot choose an entrypoint for it.
const fakeGoServicesRepository = "acme/go-services"

// fakeEntrypointError is the API's 422 for an entrypoint that is missing or
// that it does not accept.
func fakeEntrypointError(req client.CreateApplicationRequest) error {
	if req.Repository != fakeGoServicesRepository {
		return nil
	}
	if req.Entrypoint == nil {
		return fmt.Errorf("Select an entrypoint: ./cmd/api or ./cmd/worker.")
	}
	if !strings.HasPrefix(*req.Entrypoint, "./") {
		return fmt.Errorf("The entrypoint %q is invalid.", *req.Entrypoint)
	}
	return nil
}

func (f *fakeCloud) createApplication(w http.ResponseWriter, r *http.Request) {
	var req client.CreateApplicationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	if req.StarterKit != nil && !fakeStarterKits[*req.StarterKit] {
		writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("The selected starter kit is not available."))
		return
	}
	if refuseSourceControlProvider(w, req.SourceControlProviderType) {
		return
	}
	if err := fakeEntrypointError(req); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	// Like the real API, a starter kit only creates a new repository. Here a
	// repository exists once an application used it, which a starter kit made
	// or a create or move without one needed.
	provider := fakeCreateProvider(req)
	if req.StarterKit != nil && f.repositories[fakeRepositoryKey(provider, req.Repository)] {
		writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("The repository already exists. Starter kits always create a new repository."))
		return
	}
	f.repositories[fakeRepositoryKey(provider, req.Repository)] = true
	f.seq++
	id := fmt.Sprintf("app-%d", f.seq)
	app := &client.ApplicationData{
		ID:   id,
		Type: "applications",
		Attributes: client.ApplicationAttributes{
			Name:                      req.Name,
			Slug:                      slugify(req.Name),
			Region:                    req.Region,
			Repository:                fakeRepository(req.Repository, provider),
			RootDirectory:             req.RootDirectory,
			SourceControlProviderType: &provider,
		},
	}
	// starter_kit and entrypoint are create-only and not reported back.
	f.appCreates = append(f.appCreates, req)
	f.apps[id] = app

	// Like the real API, the application comes with a default environment on
	// the repository's default branch, which the API refuses to delete.
	branch := *app.Attributes.Repository.DefaultBranch
	env := f.newEnvironment(id, defaultEnvironmentName(branch), branch)
	// The application's cluster_id places its default environment.
	env.Attributes.ClusterID = req.ClusterID
	f.serveEnvironment(env, req.Serving, req.BuildCommand)
	app.Relationships.DefaultEnvironment = client.Relationship{
		Data: &client.ResourceIdentifier{Type: "environments", ID: env.ID},
	}
	view := f.applicationView(r, app)
	if f.loseRepositories > 0 {
		f.loseRepositories--
		app.Attributes.Repository = nil
	}
	writeJSON(w, http.StatusCreated, client.Document[client.ApplicationData]{Data: view})
}

// fakeRepository is the repository of that name on a source-control provider.
// Its default branch is laravel/laravel's real one, 13.x, on GitHub, main for
// every other GitHub repository, and master on any other provider, so a
// provider switch shows another repository.
func fakeRepository(name, provider string) *client.ApplicationRepository {
	branch := "main"
	switch {
	case provider != "github":
		branch = "master"
	case name == "laravel/laravel":
		branch = "13.x"
	}
	return &client.ApplicationRepository{FullName: name, DefaultBranch: &branch}
}

// defaultEnvironmentName names an application's default environment the way
// Laravel Cloud does: "production" for a production-like branch, otherwise
// the branch with characters outside [A-Za-z0-9 _-] made spaces, so 13.x
// gives "13 x".
func defaultEnvironmentName(branch string) string {
	switch strings.ToLower(branch) {
	case "production", "prod", "main", "master", "live":
		return "production"
	}
	return strings.TrimSpace(regexp.MustCompile(`[^A-Za-z0-9 _-]`).ReplaceAllString(branch, " "))
}

// applicationView renders an application as the API does: relationships only
// when the request includes them.
func (f *fakeCloud) applicationView(r *http.Request, app *client.ApplicationData) client.ApplicationData {
	out := *app
	// framework and language are the default environment's.
	if env := f.envs[app.Relationships.DefaultEnvironment.RelatedID()]; env != nil {
		out.Attributes.Framework = env.Attributes.Framework
		out.Attributes.Language = env.Attributes.Language
	}
	if !strings.Contains(r.URL.Query().Get("include"), "defaultEnvironment") {
		out.Relationships = client.ApplicationRelationships{}
	}
	return out
}

// listApplications lists the applications in the order they were created,
// keeping those whose name, region and slug contain each filter value given.
func (f *fakeCloud) listApplications(w http.ResponseWriter, r *http.Request) {
	filters, ok := listFilters(w, r, []string{"name", "region", "slug"})
	if !ok {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	ids := make([]string, 0, len(f.apps))
	for id := range f.apps {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return fakeSeq(ids[i]) < fakeSeq(ids[j]) })

	out := []client.ApplicationData{}
	for _, id := range ids {
		app := f.apps[id]
		if !strings.Contains(app.Attributes.Name, filters["name"]) ||
			!strings.Contains(app.Attributes.Region, filters["region"]) ||
			!strings.Contains(app.Attributes.Slug, filters["slug"]) {
			continue
		}
		out = append(out, f.applicationView(r, app))
	}
	writeJSON(w, http.StatusOK, client.ListDocument[client.ApplicationData]{Data: out})
}

// fakeSeq is the sequence number that ends a fake ID such as "app-12", so
// IDs can be sorted in the order they were created.
func fakeSeq(id string) int {
	n, _ := strconv.Atoi(id[strings.LastIndex(id, "-")+1:])
	return n
}

func (f *fakeCloud) getApplication(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.refuseApplicationReads {
		writeError(w, http.StatusForbidden, fmt.Errorf("This action is unauthorized."))
		return
	}
	app, ok := f.apps[r.PathValue("id")]
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("application not found"))
		return
	}
	doc := client.Document[client.ApplicationData]{Data: f.applicationView(r, app)}
	// include=defaultEnvironment also puts the environment itself in included.
	if env := f.envs[doc.Data.Relationships.DefaultEnvironment.RelatedID()]; env != nil {
		attrs, _ := json.Marshal(env.Attributes)
		doc.Included = append(doc.Included, client.ResourceObject{ID: env.ID, Type: "environments", Attributes: attrs})
	}
	writeJSON(w, http.StatusOK, doc)
}

func (f *fakeCloud) updateApplication(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var req client.UpdateApplicationRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// A JSON null leaves the pointer nil; the API reads it as "turn off".
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	if v, ok := body["slack_channel"]; ok && v == nil {
		req.SlackChannel = &client.NullableString{Null: true}
	}
	if refuseSourceControlProvider(w, req.SourceControlProviderType) {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	app, ok := f.apps[r.PathValue("id")]
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("application not found"))
		return
	}
	f.appUpdates = append(f.appUpdates, req)
	if req.Name != nil {
		app.Attributes.Name = *req.Name
	}
	if req.Slug != nil {
		app.Attributes.Slug = *req.Slug
	}
	if req.SlackChannel != nil {
		// null turns Slack notifications off.
		app.Attributes.SlackChannel = nil
		if !req.SlackChannel.Null {
			app.Attributes.SlackChannel = ptr(req.SlackChannel.Value)
		}
	}
	if req.Repository != nil {
		// The provider type tells the API where to look the repository up, so
		// the same name on another provider is another repository.
		provider := "github"
		if p := app.Attributes.SourceControlProviderType; p != nil {
			provider = *p
		}
		moved := req.SourceControlProviderType != nil && *req.SourceControlProviderType != provider
		if moved {
			provider = *req.SourceControlProviderType
		}
		f.repositories[fakeRepositoryKey(provider, *req.Repository)] = true
		if cur := app.Attributes.Repository; cur == nil || cur.FullName != *req.Repository {
			moved = true
		}
		// Laravel Cloud clears root_directory when the new repository lacks
		// that directory. The fake's repositories hold no files, except that
		// GitHub ones named like the directory's parent keep it.
		if moved && app.Attributes.RootDirectory != nil &&
			(provider != "github" || !strings.HasPrefix(*req.Repository, "acme/monorepo")) {
			app.Attributes.RootDirectory = nil
		}
		// The branches belonged to the old repository, so Laravel Cloud
		// detaches them from every environment.
		if moved {
			for _, envID := range f.appEnvs[app.ID] {
				if env := f.envs[envID]; env != nil {
					env.Relationships.Branch = client.Relationship{}
					env.BranchName = ""
					// Read-only build tokens exist only for GitHub.
					if provider != "github" {
						env.Attributes.UsesReadOnlyBuildToken = ptr(false)
					}
				}
			}
		}
		app.Attributes.Repository = fakeRepository(*req.Repository, provider)
		app.Attributes.SourceControlProviderType = &provider
	}
	if req.DefaultEnvironmentID != nil {
		app.Relationships.DefaultEnvironment = client.Relationship{
			Data: &client.ResourceIdentifier{Type: "environments", ID: *req.DefaultEnvironmentID},
		}
	}
	writeJSON(w, http.StatusOK, client.Document[client.ApplicationData]{Data: f.applicationView(r, app)})
}

func (f *fakeCloud) deleteApplication(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	// Deleting an application deletes its environments with it.
	id := r.PathValue("id")
	for _, envID := range f.appEnvs[id] {
		delete(f.envs, envID)
	}
	delete(f.appEnvs, id)
	delete(f.apps, id)
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Environment handlers
// ---------------------------------------------------------------------------

// listEnvironments lists an application's environments, keeping those whose
// name, slug and status contain each filter value given.
func (f *fakeCloud) listEnvironments(w http.ResponseWriter, r *http.Request) {
	filters, ok := listFilters(w, r, []string{"name", "slug", "status"})
	if !ok {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	appID := r.PathValue("id")
	out := []client.EnvironmentData{}
	for _, envID := range f.appEnvs[appID] {
		env, ok := f.envs[envID]
		if !ok ||
			!strings.Contains(env.Attributes.Name, filters["name"]) ||
			!strings.Contains(env.Attributes.Slug, filters["slug"]) ||
			!strings.Contains(env.Attributes.Status, filters["status"]) {
			continue
		}
		out = append(out, f.environmentView(env))
	}
	writeJSON(w, http.StatusOK, client.ListDocument[client.EnvironmentData]{Data: out})
}

// environmentView is an environment as the API reports it. Like the API, it
// reports the AWS role and its trust policy only for an environment on a
// dedicated cluster in an organization with bring your own IAM role.
func (f *fakeCloud) environmentView(env *client.EnvironmentData) client.EnvironmentData {
	view := *env
	if f.hideUsesFlags {
		view.Attributes.UsesVanityDomain = nil
		view.Attributes.UsesPurgeEdgeCacheOnDeploy = nil
		view.Attributes.UsesReadOnlyBuildToken = nil
		view.Attributes.UsesHTTPBasicAuth = nil
	}
	if f.hideCreateOnly {
		view.Attributes.EdgeNetworkID = nil
		view.Attributes.ClusterID = nil
	}
	view.Attributes.AwsRoleArn = client.ReportedString{}
	view.Attributes.AwsTrustPolicy = nil
	if f.byoiam && env.Attributes.ClusterID != nil {
		view.Attributes.AwsRoleArn = client.ReportedString{Reported: true, Value: env.Attributes.AwsRoleArn.Value}
		view.Attributes.AwsTrustPolicy = ptr(fakeTrustPolicy(env.ID))
	}
	return view
}

// fakeTrustPolicy is the trust policy an environment's AWS role must have.
func fakeTrustPolicy(envID string) string {
	return `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::111111111111:role/workload"},` +
		`"Action":["sts:AssumeRole","sts:TagSession"],"Condition":{"StringEquals":{"sts:ExternalId":"` + envID + `"}}}]}`
}

// awsRoleError is the API's 422 for an aws_role_arn it refuses. Null and the
// current role always pass.
func (f *fakeCloud) awsRoleError(env *client.EnvironmentData, req client.UpdateEnvironmentRequest) error {
	r := req.AwsRoleArn
	if r == nil || r.Null || ptrValue(env.Attributes.AwsRoleArn.Value) == r.Value {
		return nil
	}
	switch {
	case !regexp.MustCompile(`^arn:aws:iam::\d{12}:role/[\w+=,.@/-]+$`).MatchString(r.Value):
		return fmt.Errorf("the AWS role ARN must be a valid IAM role ARN")
	case !f.byoiam:
		return fmt.Errorf("an AWS role needs bring your own IAM role, which is not enabled for this organization")
	case env.Attributes.ClusterID == nil:
		return fmt.Errorf("an AWS role is available only for an environment on a dedicated cluster")
	}
	return nil
}

// environmentDoc renders an environment the way the API does for
// include=application,branch: the branch is a relationship, so its name is
// only reachable through the document's included section.
func (f *fakeCloud) environmentDoc(env *client.EnvironmentData) client.Document[client.EnvironmentData] {
	doc := client.Document[client.EnvironmentData]{Data: f.environmentView(env)}
	if id := env.Relationships.Branch.RelatedID(); id != "" {
		attrs, _ := json.Marshal(map[string]string{"name": env.BranchName})
		doc.Included = append(doc.Included, client.ResourceObject{
			ID:         id,
			Type:       "branches",
			Attributes: attrs,
		})
	}
	return doc
}

func (f *fakeCloud) createEnvironment(w http.ResponseWriter, r *http.Request) {
	var req client.CreateEnvironmentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	// Laravel Cloud checks the branch against its record of the application's
	// repository, so an application without one refuses every branch, and so
	// does one whose branches are not synced yet.
	appID := r.PathValue("id")
	app, ok := f.apps[appID]
	if ok && (app.Attributes.Repository == nil || f.unsyncedBranches > 0) {
		if app.Attributes.Repository != nil {
			f.unsyncedBranches--
		}
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"message": "The selected branch is no longer available.",
			"errors":  map[string][]string{"branch": {"The selected branch is no longer available."}},
		})
		return
	}
	// Without a serving mode, a new environment of an application that has a
	// static one is static too, with its build command.
	serving, build := req.Serving, req.BuildCommand
	if serving == nil {
		for _, id := range f.appEnvs[appID] {
			if e := f.envs[id]; e != nil && e.Attributes.Serving.Mode == "static" {
				serving = &client.ServingRequest{Mode: "static", Root: client.NullableString{Value: ptrValue(e.Attributes.Serving.Root), Null: e.Attributes.Serving.Root == nil}}
				if build == nil {
					build = e.Attributes.BuildCommand
				}
				break
			}
		}
	}
	env := f.newEnvironment(appID, req.Name, req.Branch)
	// The API reads an empty string as null.
	if ptrValue(req.ClusterID) != "" {
		env.Attributes.ClusterID = req.ClusterID
	}
	if ptrValue(req.EdgeNetworkID) != "" {
		env.Attributes.EdgeNetworkID = req.EdgeNetworkID
	}
	f.serveEnvironment(env, serving, build)
	writeJSON(w, http.StatusCreated, f.environmentDoc(env))
}

// newEnvironment stores a freshly created environment. The caller holds f.mu.
func (f *fakeCloud) newEnvironment(appID, name, branch string) *client.EnvironmentData {
	f.seq++
	id := fmt.Sprintf("env-%d", f.seq)
	// Like the real API, every new environment gets a generated vanity
	// hostname in the organization's zone.
	vanity := fmt.Sprintf("%s-%s-%d.%s", appID, slugify(name), f.seq, fakeVanityZone)
	// Defaults model a freshly-created environment before any settings PATCH.
	env := &client.EnvironmentData{
		ID:   id,
		Type: "environments",
		Attributes: client.EnvironmentAttributes{
			Name:   name,
			Slug:   slugify(name),
			Status: "active",
			// The real API picks a random color; the timeouts are its defaults.
			Color:           ptr("blue"),
			Timeout:         ptr(int64(20)),
			ShutdownTimeout: ptr(int64(30)),
			// Every environment has an edge network, chosen or not.
			EdgeNetworkID: ptr(fakeDefaultEdgeNetworkID),
			// Laravel Cloud turns both on for a new environment.
			UsesVanityDomain:           ptr(true),
			UsesPurgeEdgeCacheOnDeploy: ptr(true),
			UsesReadOnlyBuildToken:     ptr(f.onGitHub(appID)),
			UsesHTTPBasicAuth:          ptr(false),
			// A new environment's app instance is the smallest Flex size,
			// which hibernates.
			UsesHibernation:    ptr(true),
			PHPMajorVersion:    "8.4",
			NodeVersion:        "20",
			VanityDomain:       &vanity,
			NetworkSettings:    newEnvironmentNetwork("default"),
			Serving:            &client.EnvironmentServing{Mode: "process"},
			BuildCommand:       ptr("composer install --no-dev"),
			BuildAddons:        &[]string{},
			BuildAddonVersions: map[string]string{},
			DisplayName:        ptr(name),
			Framework:          ptr("laravel"),
			Language:           ptr("php"),
			PostDeployCommand:  client.ReportedString{Reported: f.postDeploy},
			ErrorMonitoring:    f.newErrorMonitoring(),
		},
		// The real API reports the owning application under
		// relationships.application when include=application is requested.
		// Import depends on it: the import id names the environment alone.
		Relationships: client.EnvironmentRelationships{
			Application: client.Relationship{
				Data: &client.ResourceIdentifier{Type: "applications", ID: appID},
			},
			Branch: client.Relationship{
				Data: &client.ResourceIdentifier{Type: "branches", ID: "branch-" + id},
			},
		},
		// The API models branch as a relationship, so the name is only
		// reachable through the document's included section.
		BranchName: branch,
	}
	f.envs[id] = env
	f.appEnvs[appID] = append(f.appEnvs[appID], id)
	f.newAppInstance(id)
	return env
}

// serveEnvironment applies the serving mode and build command an environment
// is created with. Like Cloud, it uses the build command only for a static
// site, which builds nothing without one and has no post-deploy command.
func (f *fakeCloud) serveEnvironment(env *client.EnvironmentData, serving *client.ServingRequest, build *string) {
	if serving == nil || serving.Mode != "static" {
		return
	}
	root := ptr(serving.Root.Value)
	if serving.Root.Null {
		root = nil
	}
	env.Attributes.Serving = &client.EnvironmentServing{Mode: "static", Root: root}
	env.Attributes.BuildCommand = build
	env.Attributes.PostDeployCommand = client.ReportedString{}
}

func ptrValue(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// fakeVanityZone is the zone vanity hostnames live in. An organization's zone
// can be laravel-demo.cloud rather than laravel.cloud, so the provider must
// not assume either.
const fakeVanityZone = "laravel-demo.cloud"

func (f *fakeCloud) setVanityDomain(w http.ResponseWriter, r *http.Request) {
	var req client.UpdateVanityDomainRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	env, ok := f.envs[r.PathValue("id")]
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("environment not found"))
		return
	}
	if f.failVanityDomains > 0 {
		f.failVanityDomains--
		writeError(w, http.StatusInternalServerError, fmt.Errorf("server error"))
		return
	}
	// Like the real API, it refuses while vanity domains are off.
	if u := env.Attributes.UsesVanityDomain; u != nil && !*u {
		writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("This environment does not have vanity domains enabled."))
		return
	}
	// The real API takes one DNS label and reports the full hostname.
	if !regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`).MatchString(req.Name) || len(req.Name) < 3 {
		writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("the domain must have 63 characters or fewer, contain only lowercase letters, numbers, and dashes"))
		return
	}
	if f.limitVanityDomains && f.vanityDomainsSet[env.ID] {
		writeError(w, http.StatusTooManyRequests, fmt.Errorf("The vanity domain may only be updated once every 30 minutes."))
		return
	}
	host := req.Name + "." + fakeVanityZone
	env.Attributes.VanityDomain = &host
	f.vanityDomainsSet[env.ID] = true
	writeJSON(w, http.StatusOK, f.environmentDoc(env))
}

func (f *fakeCloud) getEnvironment(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	id := r.PathValue("id")
	env, ok := f.envs[id]
	if !ok || f.subdomains.hideTargets {
		writeError(w, http.StatusNotFound, fmt.Errorf("environment not found"))
		return
	}
	// The real API reports the environment's variables here -- there is no GET
	// on /environments/{id}/variables, that route answers 405 -- so this is
	// where the variables resource reads them back from.
	vars := f.resolvedVariables(id)
	env.Attributes.EnvironmentVariables = &vars
	if f.hideVariables {
		env.Attributes.EnvironmentVariables = nil
	}
	doc := f.environmentDoc(env)
	include := r.URL.Query().Get("include")
	for name, rel := range map[string]**client.Relationship{
		"database":             &doc.Data.Relationships.Database,
		"cache":                &doc.Data.Relationships.Cache,
		"websocketApplication": &doc.Data.Relationships.WebsocketApplication,
	} {
		if !strings.Contains(include, name) {
			continue
		}
		*rel = &client.Relationship{}
		if related := f.attachments[id][name]; related != "" {
			(*rel).Data = &client.ResourceIdentifier{ID: related}
		}
	}
	if strings.Contains(include, "bucketKeys") {
		doc.Data.Relationships.BucketKeys = f.attachedBucketKeys(id)
	}
	if strings.Contains(include, "primaryDomain") && !f.hidePrimaryDomain {
		doc.Data.Relationships.PrimaryDomain = f.primaryDomain(id)
	}
	writeJSON(w, http.StatusOK, f.withSecretsRelationship(r, id, doc))
}

func (f *fakeCloud) updateEnvironment(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var req client.UpdateEnvironmentRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// A JSON null leaves a pointer field nil, which reads as "not sent". The
	// API treats null as "clear", so restore that from the raw body.
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	restoreNulls(&req, body)

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failEnvUpdates > 0 {
		f.failEnvUpdates--
		writeError(w, http.StatusInternalServerError, fmt.Errorf("server error"))
		return
	}
	if req.CacheID != nil {
		var cacheID string
		_ = json.Unmarshal(req.CacheID, &cacheID)
		if msg := f.cacheProvisioningError(cacheID); msg != "" {
			writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("%s", msg))
			return
		}
	}
	f.envUpdateBodies = append(f.envUpdateBodies, body)

	env, ok := f.envs[r.PathValue("id")]
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("environment not found"))
		return
	}
	if err := f.awsRoleError(env, req); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	if err := f.accessSettingsError(env, body); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	f.envUpdates = append(f.envUpdates, req)
	if f.promoteOnUpdate {
		// As if someone made this environment its application's default
		// while the update ran.
		if app := f.apps[env.Relationships.Application.RelatedID()]; app != nil {
			app.Relationships.DefaultEnvironment = client.Relationship{
				Data: &client.ResourceIdentifier{Type: "environments", ID: env.ID},
			}
		}
	}
	a := &env.Attributes
	if req.AwsRoleArn != nil {
		a.AwsRoleArn.Value = nil
		if !req.AwsRoleArn.Null {
			a.AwsRoleArn.Value = ptr(req.AwsRoleArn.Value)
		}
	}
	if req.Branch != nil {
		env.BranchName = *req.Branch
		env.Relationships.Branch = client.Relationship{
			Data: &client.ResourceIdentifier{Type: "branches", ID: "branch-" + env.ID},
		}
	}
	if req.Name != nil {
		a.Name = *req.Name
		a.DisplayName = req.Name
	}
	if req.Slug != nil {
		a.Slug = *req.Slug
	}
	// Ignored, and still 200, without the feature, as the API does.
	if req.PostDeployCommand != nil && a.PostDeployCommand.Reported {
		a.PostDeployCommand.Value = nil
		if !req.PostDeployCommand.Null {
			a.PostDeployCommand.Value = ptr(req.PostDeployCommand.Value)
		}
	}
	if req.NodeVersion != nil {
		a.NodeVersion = *req.NodeVersion
	}
	// cache_strategy is written at the top level but only ever read back from
	// network_settings.cache.strategy -- mirror that asymmetry faithfully.
	if req.CacheStrategy != nil {
		a.NetworkSettings.Cache.Strategy = *req.CacheStrategy
	}
	for name, raw := range map[string]json.RawMessage{
		"database":             req.DatabaseSchemaID,
		"cache":                req.CacheID,
		"websocketApplication": req.WebsocketApplicationID,
	} {
		if raw == nil {
			continue
		}
		var related string
		_ = json.Unmarshal(raw, &related) // null leaves it empty: detached
		if f.attachments == nil {
			f.attachments = map[string]map[string]string{}
		}
		if f.attachments[env.ID] == nil {
			f.attachments[env.ID] = map[string]string{}
		}
		f.attachments[env.ID][name] = related
	}
	if err := f.applyEnvironmentSettings(env, req); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	f.applyAccessSettings(env, req)
	// sleep_timeout is never reported, but it turns sleep mode on -- unless
	// the size cannot hibernate, in which case the real API turns sleep mode
	// and the wake-up interval off and still answers 200. An interval sent
	// without sleep_timeout is stored either way (applied above).
	if req.SleepTimeout != nil {
		a.UsesHibernation = ptr(!f.cannotHibernate[env.ID])
		if f.cannotHibernate[env.ID] {
			a.HibernationWakeUpInterval = nil
		}
	}
	if req.UsesPushToDeploy != nil {
		a.UsesPushToDeploy = *req.UsesPushToDeploy
	}
	if req.UsesVanityDomain != nil {
		a.UsesVanityDomain = ptr(*req.UsesVanityDomain)
	}
	if req.UsesPurgeEdgeCacheOnDeploy != nil {
		a.UsesPurgeEdgeCacheOnDeploy = ptr(*req.UsesPurgeEdgeCacheOnDeploy)
	}
	if req.UsesDeployHook != nil {
		a.UsesDeployHook = *req.UsesDeployHook
		a.DeployHookURL = nil
		if a.UsesDeployHook {
			a.DeployHookURL = ptr("https://cloud.laravel.com/deploy-hooks/" + env.ID + "/token")
		}
	}
	if req.UsesOctane != nil {
		a.UsesOctane = *req.UsesOctane
	}
	if req.Color != nil {
		a.Color = req.Color
	}
	if req.Timeout != nil {
		a.Timeout = ptr(int64(*req.Timeout))
	}
	if req.ShutdownTimeout != nil {
		a.ShutdownTimeout = ptr(int64(*req.ShutdownTimeout))
	}
	// uses_purge_edge_cache_on_deploy is accepted here and deliberately
	// dropped: the real API has no response attribute for it, and a fake that
	// echoed it back would mask a non-converging plan.
	// php_version is sent as "major:minor"; the API only ever reports the major
	// version back via php_major_version.
	if req.PHPVersion != nil {
		a.PHPMajorVersion = majorPHPVersion(*req.PHPVersion)
	}
	// Optional text fields: an empty string clears the value (reported as null).
	if req.BuildCommand != nil {
		a.BuildCommand = nilIfEmpty(*req.BuildCommand)
	}
	if req.DeployCommand != nil {
		a.DeployCommand = nilIfEmpty(*req.DeployCommand)
	}
	// Branch is write-only and not part of the API response, so it is accepted
	// and discarded.
	writeJSON(w, http.StatusOK, f.environmentDoc(env))
}

func (f *fakeCloud) deleteEnvironment(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	id := r.PathValue("id")
	for _, app := range f.apps {
		if app.Relationships.DefaultEnvironment.RelatedID() == id {
			writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("You cannot delete the production environment. "+
				"To delete it, first set another environment as the production environment."))
			return
		}
	}
	if f.failEnvDeletes > 0 {
		f.failEnvDeletes--
		writeError(w, http.StatusInternalServerError, fmt.Errorf("server error"))
		return
	}
	delete(f.envs, id)
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// disablePacing turns off the provider's client-side rate limits for a test
// against a fake API.
func disablePacing(t *testing.T) {
	t.Setenv("LARAVEL_CLOUD_MAX_REQUESTS_PER_MINUTE", "0")
	t.Setenv("LARAVEL_CLOUD_MAX_CREATE_REQUESTS_PER_MINUTE", "0")
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// fakeVariableReference is the fake's own copy of the reference pattern, so a
// mistake in the provider's copy cannot hide in both.
var fakeVariableReference = regexp.MustCompile(`\$\{([A-Za-z0-9_.]+)\}`)

// resolvedVariables lists an environment's variables the way the API reports
// them: in the order they were added, each ${NAME} replaced by the value of a
// variable above it, and any other reference left as written. Call it with
// f.mu held.
func (f *fakeCloud) resolvedVariables(envID string) []client.EnvironmentVariable {
	stored := f.vars[envID]
	order := make([]string, 0, len(stored))
	listed := make(map[string]bool, len(stored))
	for _, k := range f.varOrder[envID] {
		if _, ok := stored[k]; ok && !listed[k] {
			order = append(order, k)
			listed[k] = true
		}
	}
	var rest []string
	for k := range stored {
		if !listed[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	order = append(order, rest...)

	above := make(map[string]string, len(order))
	vars := make([]client.EnvironmentVariable, 0, len(order))
	for _, k := range order {
		value := fakeVariableReference.ReplaceAllStringFunc(stored[k], func(ref string) string {
			if v, ok := above[strings.TrimSuffix(strings.TrimPrefix(ref, "${"), "}")]; ok {
				return v
			}
			return ref
		})
		above[k] = value
		vars = append(vars, client.EnvironmentVariable{Key: k, Value: value})
	}
	return vars
}

func writeError(w http.ResponseWriter, status int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": err.Error()})
}

func slugify(name string) string {
	return strings.ReplaceAll(strings.ToLower(name), " ", "-")
}

func majorPHPVersion(v string) string {
	return strings.SplitN(v, ":", 2)[0]
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// newEnvironmentNetwork builds the response-side network_settings object with
// the given cache strategy and the platform's defaults for everything else.
func newEnvironmentNetwork(strategy string) client.EnvironmentNetwork {
	var n client.EnvironmentNetwork
	n.Cache.Strategy = strategy
	n.ResponseHeaders = client.EnvironmentResponseHeaders{
		Frame:       ptr("deny"),
		ContentType: ptr("nosniff"),
		RobotsTag:   ptr("index, follow"),
		HSTS:        &client.HSTS{},
	}
	n.Firewall = client.EnvironmentFirewall{BlockPath: ptr(true), BrowserIntegrityCheck: ptr(true)}
	return n
}

func ptr[T any](v T) *T { return &v }
