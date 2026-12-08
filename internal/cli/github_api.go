package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// defaultGitHubAPIBase is the public GitHub REST endpoint.
const defaultGitHubAPIBase = "https://api.github.com"

// githubAPIBase returns the REST base URL to use: BLEAT_GITHUB_API_BASE when set
// (a test seam for pointing the client at an httptest server), else api.github.com.
func githubAPIBase() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("BLEAT_GITHUB_API_BASE")), "/"); v != "" {
		return v
	}
	return defaultGitHubAPIBase
}

// maxRateWait caps a single rate-limit wait. The overall budget for one push is
// therefore one bounded wait of at most maxRateWait per blocked request, after
// which the request is retried once and, if still limited, the push aborts with
// a resume-safe error (each issue is saved as push progress, so a re-run picks
// up where it stopped).
const maxRateWait = 60 * time.Second

// ghRemoteIssue is the subset of the GitHub issue object bleat actually reads:
// the REST id (sub-issue linking), number and html_url (matching + report), the
// body (embedded marker scan), and PullRequest (to exclude issues-endpoint PRs).
type ghRemoteIssue struct {
	ID      int    `json:"id"`
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
	Body    string `json:"body"`
	// PullRequest is non-nil for issues-endpoint entries that are really PRs;
	// they are excluded from the mirror index.
	PullRequest *struct{} `json:"pull_request"`
}

// ghRemoteComment is one GitHub issue comment. Dedup keys on Body (the embedded
// bleat marker); the remote id is not read, so it is not decoded.
type ghRemoteComment struct {
	Body string `json:"body"`
}

// ghError is a non-2xx HTTP response, carrying the status so callers can special
// case a 422 assignee rejection without re-parsing text.
type ghError struct {
	Status  int
	Message string // GitHub's "message" field, when present
	Body    string // raw response body for diagnostics
}

func (e *ghError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("github API %d: %s", e.Status, e.Message)
	}
	return fmt.Sprintf("github API %d: %s", e.Status, strings.TrimSpace(e.Body))
}

// ghClient is a minimal sequential GitHub REST client. It performs one HTTP
// request at a time (no concurrent fan-out) and honors rate-limit headers with a
// single bounded wait + retry.
type ghClient struct {
	baseURL string
	token   string
	http    *http.Client
	sleep   func(time.Duration) // injectable for tests
	now     func() time.Time    // injectable for tests
}

// newGHClient builds a client for token against baseURL; an empty baseURL means
// the public api.github.com. The base URL is threaded in rather than read from a
// package variable so tests point at an httptest server with no global mutation.
func newGHClient(token, baseURL string) *ghClient {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = defaultGitHubAPIBase
	}
	return &ghClient{
		baseURL: baseURL,
		token:   token,
		http:    &http.Client{Timeout: 30 * time.Second},
		sleep:   time.Sleep,
		now:     time.Now,
	}
}

// request performs one API call, returning status, body and headers. A 403/429
// that carries rate-limit guidance triggers exactly one bounded wait + retry; a
// plain 403 (no rate-limit headers) is returned as-is for the caller to map.
func (c *ghClient) request(ctx context.Context, method, path string, body any) (int, []byte, http.Header, error) {
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, nil, err
		}
		payload = b
	}
	status, data, hdr, err := c.send(ctx, method, path, payload)
	if err != nil {
		return status, data, hdr, err
	}
	if status == http.StatusForbidden || status == http.StatusTooManyRequests {
		if wait, ok := rateLimitWait(hdr, c.now()); ok {
			if wait > maxRateWait {
				wait = maxRateWait
			}
			c.sleep(wait)
			status, data, hdr, err = c.send(ctx, method, path, payload)
		}
	}
	return status, data, hdr, err
}

// send issues exactly one HTTP request.
func (c *ghClient) send(ctx context.Context, method, path string, body []byte) (int, []byte, http.Header, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rdr)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "bleat")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, resp.Header, err
	}
	return resp.StatusCode, data, resp.Header, nil
}

// rateLimitWait reads Retry-After, or X-RateLimit-Reset when the remaining count
// has hit zero, and returns how long to wait. ok=false means the response is not
// a rate-limit signal (so it is a genuine error).
func rateLimitWait(hdr http.Header, now time.Time) (time.Duration, bool) {
	if ra := strings.TrimSpace(hdr.Get("Retry-After")); ra != "" {
		if secs, err := strconv.Atoi(ra); err == nil && secs >= 0 {
			return time.Duration(secs) * time.Second, true
		}
	}
	if hdr.Get("X-RateLimit-Remaining") == "0" {
		if reset := strings.TrimSpace(hdr.Get("X-RateLimit-Reset")); reset != "" {
			if unix, err := strconv.ParseInt(reset, 10, 64); err == nil {
				wait := time.Unix(unix, 0).Sub(now)
				if wait < 0 {
					wait = 0
				}
				return wait, true
			}
		}
	}
	return 0, false
}

// decodeJSON unmarshals a 2xx JSON response body (array OR object) into out,
// turning a non-2xx into a *ghError. It is the SINGLE place a *ghError is built
// from a response, so every endpoint classifies HTTP failures identically. An
// empty 2xx body is not an error.
func decodeJSON(status int, data []byte, out any) error {
	if status < 200 || status >= 300 {
		var m struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &m)
		return &ghError{Status: status, Message: m.Message, Body: string(data)}
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

// listIssues fetches every issue in repo (state=all, paginated) so the push
// planner can index them by embedded marker and canonical URL. PRs are included
// by the endpoint but flagged; the index excludes them.
func (c *ghClient) listIssues(ctx context.Context, repo string) ([]*ghRemoteIssue, error) {
	var all []*ghRemoteIssue
	for page := 1; ; page++ {
		path := fmt.Sprintf("/repos/%s/issues?state=all&per_page=100&page=%d", repo, page)
		status, data, _, err := c.request(ctx, http.MethodGet, path, nil)
		if err != nil {
			return nil, err
		}
		var batch []*ghRemoteIssue
		if err := decodeJSON(status, data, &batch); err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(batch) < 100 {
			return all, nil
		}
	}
}

// listCommentMarkers fetches every comment on one remote issue and returns the
// set of bleat comment-id markers already present, for create-missing dedup.
func (c *ghClient) listCommentMarkers(ctx context.Context, repo string, number int) (map[string]bool, error) {
	seen := map[string]bool{}
	for page := 1; ; page++ {
		path := fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=100&page=%d", repo, number, page)
		status, data, _, err := c.request(ctx, http.MethodGet, path, nil)
		if err != nil {
			return nil, err
		}
		var batch []ghRemoteComment
		if err := decodeJSON(status, data, &batch); err != nil {
			return nil, err
		}
		for _, cm := range batch {
			for _, id := range markersIn(cm.Body) {
				seen[id] = true
			}
		}
		if len(batch) < 100 {
			return seen, nil
		}
	}
}

// createIssue POSTs a new issue.
func (c *ghClient) createIssue(ctx context.Context, repo string, p ghPayload) (*ghRemoteIssue, error) {
	body := map[string]any{
		"title":  p.Title,
		"body":   p.Body,
		"labels": p.Labels,
	}
	if p.Assignee != "" {
		body["assignees"] = []string{p.Assignee}
	}
	status, data, _, err := c.request(ctx, http.MethodPost, "/repos/"+repo+"/issues", body)
	if err != nil {
		return nil, err
	}
	var out ghRemoteIssue
	if err := decodeJSON(status, data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// updateIssue PATCHes an existing issue. state, title, body, labels and assignee
// are all set so a single call fully mirrors the local issue.
func (c *ghClient) updateIssue(ctx context.Context, repo string, number int, p ghPayload) (*ghRemoteIssue, error) {
	body := map[string]any{
		"title":  p.Title,
		"body":   p.Body,
		"labels": p.Labels,
		"state":  p.State,
	}
	if p.Assignee != "" {
		body["assignees"] = []string{p.Assignee}
	} else {
		body["assignees"] = []string{}
	}
	path := fmt.Sprintf("/repos/%s/issues/%d", repo, number)
	status, data, _, err := c.request(ctx, http.MethodPatch, path, body)
	if err != nil {
		return nil, err
	}
	var out ghRemoteIssue
	if err := decodeJSON(status, data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// createComment POSTs one comment body.
func (c *ghClient) createComment(ctx context.Context, repo string, number int, body string) error {
	path := fmt.Sprintf("/repos/%s/issues/%d/comments", repo, number)
	status, data, _, err := c.request(ctx, http.MethodPost, path, map[string]string{"body": body})
	if err != nil {
		return err
	}
	var out struct{}
	return decodeJSON(status, data, &out)
}

// addSubIssue links childID (the child issue's REST id) under parentNumber via
// the documented sub-issues endpoint. This is the ONE place the sub-issue shape
// lives, so it is easy to adjust; callers treat any error as a warning.
func (c *ghClient) addSubIssue(ctx context.Context, repo string, parentNumber, childID int) error {
	path := fmt.Sprintf("/repos/%s/issues/%d/sub_issues", repo, parentNumber)
	status, data, _, err := c.request(ctx, http.MethodPost, path, map[string]any{"sub_issue_id": childID})
	if err != nil {
		return err
	}
	var out struct{}
	return decodeJSON(status, data, &out)
}

// markerRE matches a bleat embedded marker: <!-- bleat:<id> -->.
var markerRE = regexp.MustCompile(`<!--\s*bleat:([^\s]+)\s*-->`)

// markersIn returns every bleat marker id embedded in text.
func markersIn(text string) []string {
	var out []string
	for _, m := range markerRE.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

// marker builds the embedded marker footer for an issue or comment id.
func marker(id string) string { return "<!-- bleat:" + id + " -->" }

// parseIssueRef extracts owner/name and the issue number from a GitHub issue or
// API URL. ok is false when the URL does not look like an issue reference.
func parseIssueRef(url string) (ownerRepo string, number int, ok bool) {
	// Only canonical GitHub hosts are mirror-owned: a foreign host is never a
	// valid bleat<->GitHub identity (M7 schema validation).
	s := strings.TrimSpace(url)
	var path string
	switch {
	case strings.HasPrefix(s, "https://github.com/"):
		path = strings.TrimPrefix(s, "https://github.com/")
	case strings.HasPrefix(s, "https://api.github.com/"):
		path = strings.TrimPrefix(s, "https://api.github.com/")
	default:
		return "", 0, false
	}
	path = strings.TrimRight(strings.TrimSuffix(path, ".git"), "/")
	parts := strings.Split(path, "/")
	// Find /issues/<n>; owner/name are the two preceding segments, for both
	// /<owner>/<name>/issues/<n> and /repos/<owner>/<name>/issues/<n>.
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "issues" {
			if n, err := strconv.Atoi(parts[i+1]); err == nil && n > 0 && i >= 2 {
				return strings.ToLower(parts[i-2] + "/" + parts[i-1]), n, true
			}
		}
	}
	return "", 0, false
}
