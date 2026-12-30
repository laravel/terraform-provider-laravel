package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
)

const defaultBaseURL = "https://cloud.laravel.com/api"

// maxResponseSize limits response body reads to prevent unbounded memory allocation
// from unexpected large responses (e.g. HTML error pages). The largest expected
// one is a command with 1 MB of output, which JSON can make six times larger.
const maxResponseSize = 8 << 20

// defaultUserAgent names the client in Laravel Cloud's request logs when the
// caller does not give a more specific one with WithUserAgent.
const defaultUserAgent = "terraform-provider-laravel"

// requestIDHeader is the response header that carries the ID Laravel Cloud
// gives each request. Errors about a response include it, so a user can quote
// it and support can find that exact request.
const requestIDHeader = "CF-Ray"

// requestIDPattern is what a request ID may look like. A header value that
// does not match, as an unexpected proxy might send, is left out of errors.
var requestIDPattern = regexp.MustCompile(`^[0-9A-Za-z-]{1,64}$`)

// Client is the Laravel Cloud API client.
type Client struct {
	baseURL    string
	token      string
	userAgent  string
	httpClient *http.Client
	// Client-side pacing; see WithRateLimits. The limiters are nil when
	// pacing is off.
	maxPerMinute, maxCreatePerMinute    int
	limitAll, limitCreate, limitCommand *limiter
	primaryDomains                      primaryDomainsSet
	errorMonitoringOn                   errorMonitoringTurnedOn
	// subdomainWrites is held during every write to a subdomain. One can
	// redirect to another, so each write waits for the one before to finish.
	subdomainWrites sync.Mutex
}

// NewClient creates a new Laravel Cloud API client.
func NewClient(token string, opts ...ClientOption) *Client {
	c := &Client{
		baseURL:   defaultBaseURL,
		token:     token,
		userAgent: defaultUserAgent,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
	for _, opt := range opts {
		opt(c)
	}
	// Never follow redirects. Some API write routes answer with a 302 back to
	// the app root; following it downgrades POST/DELETE to GET (per RFC 7231)
	// and lands on the dashboard SPA, which hides the redirect behind an
	// "unexpected HTML" error. Surfacing the 302 is the actual diagnosis.
	if c.httpClient.CheckRedirect == nil {
		c.httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	key := c.baseURL + "\x00" + c.token
	c.limitAll = sharedLimiter(key+"\x00all", c.maxPerMinute)
	c.limitCreate = sharedLimiter(key+"\x00create", c.maxCreatePerMinute)
	if c.limitAll != nil {
		c.limitCommand = sharedLimiter(key+"\x00command", commandRequestsPerMinute)
	}
	return c
}

// ClientOption configures the Client.
type ClientOption func(*Client)

// WithBaseURL overrides the default API base URL.
func WithBaseURL(u string) ClientOption {
	return func(c *Client) { c.baseURL = u }
}

// WithUserAgent sets the User-Agent header sent with every request, so
// Laravel Cloud can tell which client and version sent it. An empty value
// keeps the default.
func WithUserAgent(ua string) ClientOption {
	return func(c *Client) {
		if ua != "" {
			c.userAgent = ua
		}
	}
}

// WithHTTPClient overrides the default HTTP client.
func WithHTTPClient(h *http.Client) ClientOption {
	return func(c *Client) { c.httpClient = h }
}

// ---------------------------------------------------------------------
// Low-level HTTP helpers
// ---------------------------------------------------------------------

// CheckPathID returns an error unless id can be one segment of a request
// path as it is. The client joins IDs into paths without escaping them, and
// url.JoinPath resolves "." and ".." while the client splits a query string
// off at "?", so an ID such as "../x" or "x?y" would send the request to
// another route. Pathf checks every ID with it.
func CheckPathID(id string) error {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\?#%") ||
		strings.IndexFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return fmt.Errorf("%q is not a valid ID: an ID can't be empty, \".\" or \"..\", or contain /, \\, ?, #, %% or spaces", id)
	}
	return nil
}

// Path is the path of an API request, which only Pathf makes. Every ID in it
// is a single path segment, so a malformed ID, such as one with "/" or "..",
// can't send a request to another route: the request fails before anything
// is sent.
type Path struct {
	path string
	err  error
}

// Pathf makes a request path from a format whose %s verbs each take one ID,
// such as Pathf("/applications/%s", id), checking each ID with CheckPathID.
// The format may end in a fixed query string.
func Pathf(format string, ids ...string) Path {
	args := make([]any, len(ids))
	for i, id := range ids {
		if err := CheckPathID(id); err != nil {
			return Path{err: err}
		}
		args[i] = id
	}
	return Path{path: fmt.Sprintf(format, args...)}
}

// withQuery adds a query string, which starts with "?" or is empty. Query
// values have to be escaped by the caller.
func (p Path) withQuery(query string) Path {
	if p.err == nil {
		p.path += query
	}
	return p
}

// Do sends a request that the typed methods can't express, such as a field set
// to null, with the same pacing and retries they get. Acceptance tests use it
// for changes they make outside Terraform.
func (c *Client) Do(ctx context.Context, method string, path Path, body, out any) error {
	return c.do(ctx, method, path, body, out)
}

// do sends one API request, paced by the client's limiters. A read that the
// API refused because of load (429, 502, 503, 504) is retried after a delay;
// a 429 also holds back every other request this process sends to the
// organization until the limit resets. Writes are sent once.
func (c *Client) do(ctx context.Context, method string, p Path, body any, out any) error {
	if p.err != nil {
		return p.err
	}
	if p.path == "" {
		return fmt.Errorf("no request path")
	}
	path := p.path
	create, command := rateClass(method, path)
	// lastErr is the error from the response a retry is waiting to replace,
	// so a context that ends before the retry still names that response.
	var lastErr error
	for retries := 0; ; retries++ {
		if err := c.waitToSend(ctx, create, command); err != nil {
			return withRequestID(err, RequestID(lastErr))
		}

		status, header, err := c.send(ctx, method, path, body, out)
		delay := retryDelay(status, header, retries+1, time.Now())
		// Any 429, a write's or a last retry's too, holds back the other
		// requests, which would otherwise keep sending into the limit.
		if status == http.StatusTooManyRequests && c.limitAll != nil {
			c.limitAll.pause(time.Now().Add(delay))
		}
		if err == nil || !shouldRetry(method, status, retries) {
			return err
		}
		lastErr = err
		if err := sleepCtx(ctx, delay); err != nil {
			return withRequestID(err, RequestID(lastErr))
		}
	}
}

// waitToSend waits on every limiter a request counts against. If a 429
// pauses the organization's budget while the request waits on the creation
// or command limit, it waits on the overall budget again before sending.
func (c *Client) waitToSend(ctx context.Context, create, command bool) error {
	for {
		if err := c.limitAll.wait(ctx); err != nil {
			return err
		}
		if create {
			if err := c.limitCreate.wait(ctx); err != nil {
				return err
			}
		}
		if command {
			if err := c.limitCommand.wait(ctx); err != nil {
				return err
			}
		}
		if !c.limitAll.paused(time.Now()) {
			return nil
		}
	}
}

// send makes one HTTP request and decodes its response into out. It returns
// the response status and headers, when there was a response, with any error.
func (c *Client) send(ctx context.Context, method, path string, body any, out any) (status int, header http.Header, err error) {
	// Split any query string off before joining: url.JoinPath treats the whole
	// argument as path segments and would escape "?" to "%3F".
	reqPath, rawQuery := path, ""
	if i := strings.IndexByte(path, '?'); i >= 0 {
		reqPath, rawQuery = path[:i], path[i+1:]
	}
	u, err := url.JoinPath(c.baseURL, reqPath)
	if err != nil {
		return 0, nil, fmt.Errorf("building URL: %w", err)
	}
	if rawQuery != "" {
		u += "?" + rawQuery
	}

	var payload []byte
	var reqBody io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, fmt.Errorf("marshaling request body: %w", err)
		}
		payload = b
		reqBody = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, u, reqBody)
	if err != nil {
		return 0, nil, fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("executing request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	status, header = resp.StatusCode, resp.Header
	defer func() { err = withRequestID(err, resp.Header.Get(requestIDHeader)) }()

	// Read one byte past the cap so a truncated body is reported as such
	// rather than as the JSON syntax error truncation would otherwise cause.
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil {
		return status, header, fmt.Errorf("reading response body: %w", err)
	}
	if len(respBody) > maxResponseSize {
		return status, header, fmt.Errorf("response from %s %s exceeds the %d byte limit", method, u, maxResponseSize)
	}

	// A redirect means the request never reached the API handler it was aimed
	// at -- report it verbatim rather than whatever the redirect target serves.
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		loc := resp.Header.Get("Location")
		if loc == "" {
			loc = "(no Location header)"
		}
		return status, header, redirectError(method, u, resp.StatusCode, loc, payload)
	}

	// Detect non-JSON responses (e.g. HTML error pages, SPA catch-all).
	// This can happen on both error and success status codes when the
	// request hits a frontend route instead of the API.
	if len(respBody) > 0 && respBody[0] == '<' {
		ct := resp.Header.Get("Content-Type")
		preview := string(respBody)
		if len(preview) > 200 {
			preview = preview[:200] + "..."
		}
		return status, header, fmt.Errorf("expected JSON response from %s %s but received Content-Type %q (status %d): %s", method, u, ct, resp.StatusCode, preview)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return status, header, &APIError{
			StatusCode: resp.StatusCode,
			Body:       string(respBody),
		}
	}

	if out != nil && len(respBody) > 0 {
		ct := resp.Header.Get("Content-Type")
		if err := json.Unmarshal(respBody, out); err != nil {
			return status, header, fmt.Errorf("decoding response from %s %s (Content-Type: %q, status %d): %w", method, u, ct, resp.StatusCode, err)
		}
	}
	return status, header, nil
}

// listAll walks every page of a paginated collection route and returns the
// concatenated items.
//
// Every collection route in the public API is paginated: the response carries
// links/meta and defaults to 100 items per page, and per_page is not honoured,
// so a single GET only ever sees the first page. Reading just that page makes a
// Read that filters a listing report "not found" for a resource that exists,
// which drops it from state and proposes recreating live infrastructure.
//
// A response with no paginator meta (LastPage zero) is treated as one complete
// page, so non-paginated routes and test fakes keep working unchanged.
func listAll[T any](ctx context.Context, c *Client, path Path) ([]T, error) {
	var all []T
	for page := 1; ; page++ {
		p := path
		if page > 1 {
			sep := "?"
			if strings.Contains(path.path, "?") {
				sep = "&"
			}
			p = path.withQuery(fmt.Sprintf("%spage=%d", sep, page))
		}

		var doc ListDocument[T]
		if err := c.do(ctx, "GET", p, nil, &doc); err != nil {
			return nil, err
		}
		all = append(all, doc.Data...)

		// An empty page also terminates: it stops a server that reports a
		// last_page it never reaches from looping.
		if doc.Meta.LastPage <= page || len(doc.Data) == 0 {
			return all, nil
		}
	}
}

// APIError is returned when the API responds with a non-2xx status code.
type APIError struct {
	StatusCode int
	Body       string
	// RequestID is the ID Laravel Cloud gave the request, or "" when the
	// response carried none.
	RequestID string
}

// requestIDError adds the request ID to an error about a response that is not
// an APIError, such as a redirect or an HTML page.
type requestIDError struct {
	err error
	id  string
}

func (e *requestIDError) Error() string { return e.err.Error() + requestIDSuffix(e.id) }

func (e *requestIDError) Unwrap() error { return e.err }

// withRequestID attaches the request ID from a response to the error about it.
func withRequestID(err error, id string) error {
	if err == nil || !requestIDPattern.MatchString(id) {
		return err
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		apiErr.RequestID = id
		return err
	}
	return &requestIDError{err: err, id: id}
}

func requestIDSuffix(id string) string {
	if id == "" {
		return ""
	}
	return " (request ID: " + id + ")"
}

// RequestID returns the ID Laravel Cloud gave the request that err is about,
// or "" when err carries none, as for a request that got no response.
func RequestID(err error) string {
	var idErr *requestIDError
	if errors.As(err, &idErr) {
		return idErr.id
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.RequestID
	}
	return ""
}

// redirectError reports a redirect the API answered instead of a JSON
// response. Laravel Cloud answers a throttled request with a 429, so a
// redirect is not a rate limit.
//
// A redirect to the app root is an API error that Laravel Cloud rendered as a
// redirect back to the dashboard, which drops the error message. For a
// request that names a repository, the likeliest such error is a failure to
// reach the source control provider while the API looks the repository up,
// so only then does the error name it. Any other destination, such as a
// sign-in page or another API URL, says more about the cause than a guess
// would, so the error reports just the status and the destination.
func redirectError(method, u string, status int, loc string, payload []byte) error {
	msg := fmt.Sprintf("%s %s was answered with an unexpected %d redirect to %s instead of a JSON response, "+
		"so the API did not complete this request", method, u, status, loc)
	if !redirectsToAppRoot(loc) {
		return errors.New(msg)
	}
	msg += ". Laravel Cloud answers some errors with a redirect to the dashboard, which drops the error message"
	if namesRepository(payload) {
		msg += ". This request names a repository, and the likeliest such error is a failure to reach the source " +
			"control provider while looking it up: check in the Laravel Cloud dashboard that the user who created " +
			"the API token still has a working connection to the source control provider and access to the " +
			"repository, then retry"
	}
	return errors.New(msg)
}

// redirectsToAppRoot reports whether a Location header points at the root of
// a site, where Laravel Cloud sends a redirect back with no page to go back to.
func redirectsToAppRoot(loc string) bool {
	target, err := url.Parse(loc)
	if err != nil {
		return false
	}
	return (target.Path == "" || target.Path == "/") && target.RawQuery == "" &&
		(target.Host != "" || strings.HasPrefix(loc, "/"))
}

// namesRepository reports whether a JSON request body has a top-level
// repository field, as creating an application, or changing its repository,
// does.
func namesRepository(payload []byte) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(payload, &fields) != nil {
		return false
	}
	_, ok := fields["repository"]
	return ok
}

func (e *APIError) Error() string {
	return fmt.Sprintf("laravel cloud API error (status %d): %s", e.StatusCode, strings.TrimRight(e.Body, " \t\r\n")) + requestIDSuffix(e.RequestID)
}

// IsNotFound returns true if the error is a 404.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == 404
}

// IsForbidden returns true if the error is a 403: the API token lacks the
// permission the request needs.
func IsForbidden(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden
}

// IsBusy returns true if the API refused the request because the resource, or
// the database cluster it belongs to, has another operation in progress -- a
// cluster that is still being created counts. The same request succeeds once
// that operation finishes.
//
// The API has no error code for this, only a 422 validation message, and the
// wording differs by route: "This database cluster is already being updated.
// Try again shortly." when creating or deleting a database, and "An update is
// already in progress for this database. Try again in a few seconds." when
// deleting a cluster or restoring one. A WebSocket server that is creating or
// updating answers "An update operation is already in progress for this
// WebSocket cluster." or, on delete, "An operation is already in progress for
// this WebSocket cluster." An environment refuses to attach a database or cache
// that is creating or updating with "The selected cache is still being
// provisioned. Try again in a few seconds." (or database, or database cluster).
// A managed queue whose SQS queue is still creating or updating refuses to be
// paused, resumed or made the default with "This queue is not available yet.
// Wait a few seconds and try again."
func IsBusy(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnprocessableEntity {
		return false
	}
	return strings.Contains(apiErr.Body, "already being updated") ||
		strings.Contains(apiErr.Body, "already in progress") ||
		strings.Contains(apiErr.Body, "still being provisioned") ||
		strings.Contains(apiErr.Body, "not available yet")
}

// IsVanityDomainLimited returns true if the API refused a vanity domain
// because the environment's was set less than 30 minutes ago: `429 {"message":
// "The vanity domain may only be updated once every 30 minutes."}`. The API's
// general rate limit answers with a 429 too, but another message.
func IsVanityDomainLimited(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusTooManyRequests &&
		strings.Contains(apiErr.Body, "vanity domain may only be updated once")
}

// IsVanityDomainsOff returns true if the API refused a vanity domain because
// vanity domains are off for the environment: `422 {"message": "This
// environment does not have vanity domains enabled."}`.
func IsVanityDomainsOff(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnprocessableEntity &&
		strings.Contains(apiErr.Body, "does not have vanity domains enabled")
}

// IsBucketHasKeys returns true if the API refused to delete a storage bucket
// because access keys are still attached to it: `422 {"filesystem": ["The
// bucket has access keys attached and cannot be deleted. Delete all its
// access keys first."]}`.
func IsBucketHasKeys(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnprocessableEntity {
		return false
	}
	return strings.Contains(apiErr.Body, "access keys attached")
}

// IsBranchUnavailable returns true if the API refused to create an environment
// because Laravel Cloud's own record of the application's branches has no row
// for the requested branch: `422 {"branch": ["The selected branch is no longer
// available."]}`. Cloud answers this while it has not yet synced a non-default
// branch of a newly connected repository, and also for an application whose
// repository is null.
func IsBranchUnavailable(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnprocessableEntity &&
		strings.Contains(apiErr.Body, "The selected branch is no longer available")
}

// IsClusterNotEmpty returns true if the API refused to delete a database
// cluster because it still has databases.
func IsClusterNotEmpty(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnprocessableEntity &&
		strings.Contains(apiErr.Body, "still has databases")
}

// RetryOnConflict retries operation up to maxAttempts when isRetryable returns
// true for the error. It respects context cancellation between attempts.
//
// An error isRetryable rejects is returned immediately. Falling through to the
// next attempt instead would re-run the operation with no delay until the
// attempt budget ran out -- turning one rejected create into 30 identical POSTs
// in a few microseconds, each able to leave behind a resource of its own.
func RetryOnConflict(ctx context.Context, maxAttempts int, interval time.Duration, operation func() error, isRetryable func(error) bool) error {
	for attempt := 1; ; attempt++ {
		err := operation()
		if err == nil {
			return nil
		}
		if attempt >= maxAttempts || !isRetryable(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}
