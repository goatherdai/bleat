package remotesync

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// DefaultGitHubAPIBase is the public GitHub REST endpoint. An empty base URL
// passed to NewGitHubRemote means this.
const DefaultGitHubAPIBase = "https://api.github.com"

// maxRateWait caps a single rate-limit wait. The overall budget for one sync
// run is therefore one bounded wait of at most maxRateWait per blocked
// request, after which the request is retried once and, if still limited,
// the run aborts with a resume-safe error (each issue is saved as progress,
// so a re-run picks up where it stopped).
const maxRateWait = 60 * time.Second

// ghError is a non-2xx HTTP response, carrying the status so callers can
// classify GitHub's 422 variants without re-parsing text.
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

// classifyGH maps GitHub's 422 variants onto the port's neutral error kinds:
// an assignee-validation rejection and an already-linked sub-issue are the
// two the apply policy reacts to (retry without assignee / no-op success).
func classifyGH(status int, msg, body string) error {
	err := &ghError{Status: status, Message: msg, Body: body}
	if status == http.StatusUnprocessableEntity {
		text := strings.ToLower(msg + "\n" + body)
		switch {
		case strings.Contains(text, "assignee"):
			return &Error{Kind: KindInvalidAssignee, Err: err}
		case strings.Contains(text, "already linked") ||
			strings.Contains(text, "already a sub-issue") ||
			strings.Contains(text, "already a sub issue") ||
			strings.Contains(text, "already_exists") ||
			strings.Contains(text, "already exists"):
			return &Error{Kind: KindAlreadyLinked, Err: err}
		}
	}
	return err
}

// ghClient is a minimal sequential GitHub REST client. It performs one HTTP
// request at a time (no concurrent fan-out) and honors rate-limit headers
// with a single bounded wait + retry.
type ghClient struct {
	baseURL string
	token   string
	http    *http.Client
	sleep   func(time.Duration) // injectable for tests
	now     func() time.Time    // injectable for tests
}

// newGHClient builds a client for token against baseURL; an empty baseURL
// means the public api.github.com.
func newGHClient(token, baseURL string) *ghClient {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DefaultGitHubAPIBase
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

// rateLimitWait reads Retry-After, or X-RateLimit-Reset when the remaining
// count has hit zero, and returns how long to wait. ok=false means the
// response is not a rate-limit signal (so it is a genuine error).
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
// turning a non-2xx into a classified error. It is the SINGLE place a
// non-2xx is classified, so every endpoint maps HTTP failures identically.
// An empty 2xx body is not an error.
func decodeJSON(status int, data []byte, out any) error {
	if status < 200 || status >= 300 {
		var m struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &m)
		return classifyGH(status, m.Message, string(data))
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

// ghRemoteIssue is the wire form of the GitHub issue object bleat reads. The
// decoder keeps the REST field names in one place; RemoteIssue is the neutral
// form every policy consumes.
type ghRemoteIssue struct {
	ID        int    `json:"id"`
	Number    int    `json:"number"`
	HTMLURL   string `json:"html_url"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	State     string `json:"state"`
	Locked    bool   `json:"locked"`
	Comments  int    `json:"comments"` // the COUNT, not the array
	CreatedAt string `json:"created_at"`
	ClosedAt  string `json:"closed_at"`
	Labels    []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Assignees []struct {
		Login string `json:"login"`
	} `json:"assignees"`
	User *struct {
		Login string `json:"login"`
	} `json:"user"`
	// PullRequest is non-nil for issues-endpoint entries that are really
	// PRs; they are excluded from the mirror index.
	PullRequest *struct{} `json:"pull_request"`
}

// neutral converts the wire form into the port's RemoteIssue.
func (g *ghRemoteIssue) neutral() *RemoteIssue {
	r := &RemoteIssue{
		ID:            g.ID,
		Number:        g.Number,
		URL:           g.HTMLURL,
		Title:         g.Title,
		Body:          g.Body,
		State:         g.State,
		Locked:        g.Locked,
		IsPullRequest: g.PullRequest != nil,
		CreatedAt:     g.CreatedAt,
		ClosedAt:      g.ClosedAt,
		CommentCount:  g.Comments,
	}
	if g.User != nil {
		r.Author = g.User.Login
	}
	for _, l := range g.Labels {
		r.Labels = append(r.Labels, l.Name)
	}
	for _, a := range g.Assignees {
		r.Assignees = append(r.Assignees, a.Login)
	}
	return r
}

// ghRemoteComment is the wire form of one GitHub issue comment.
type ghRemoteComment struct {
	ID        int    `json:"id"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
	User      *struct {
		Login string `json:"login"`
	} `json:"user"`
}

// GitHubRemote is the GitHub adapter for the Remote port, built on the same
// REST/auth/pagination seams the CLI's one-way push shipped with (M4). It is
// the ONLY place GitHub-specific types and URL shapes live.
type GitHubRemote struct {
	c *ghClient
}

// NewGitHubRemote builds the adapter for token against baseURL. An empty
// baseURL means the public api.github.com. The adapter is stdlib-only.
func NewGitHubRemote(token, baseURL string) *GitHubRemote {
	return &GitHubRemote{c: newGHClient(token, baseURL)}
}

// assertRemote conformance at compile time.
var _ Remote = (*GitHubRemote)(nil)

// List fetches every issue in repo (state=all, paginated), excluding
// issues-endpoint entries that are really pull requests.
func (g *GitHubRemote) List(ctx context.Context, repo string) ([]*RemoteIssue, error) {
	var all []*RemoteIssue
	for page := 1; ; page++ {
		path := fmt.Sprintf("/repos/%s/issues?state=all&per_page=100&page=%d", repo, page)
		status, data, _, err := g.c.request(ctx, http.MethodGet, path, nil)
		if err != nil {
			return nil, err
		}
		var batch []*ghRemoteIssue
		if err := decodeJSON(status, data, &batch); err != nil {
			return nil, err
		}
		for _, r := range batch {
			if r.PullRequest != nil {
				continue // the issues endpoint also returns PRs; not issues
			}
			all = append(all, r.neutral())
		}
		if len(batch) < 100 {
			return all, nil
		}
	}
}

// ListComments fetches every comment on one remote issue.
func (g *GitHubRemote) ListComments(ctx context.Context, repo string, number int) ([]*RemoteComment, error) {
	var all []*RemoteComment
	for page := 1; ; page++ {
		path := fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=100&page=%d", repo, number, page)
		status, data, _, err := g.c.request(ctx, http.MethodGet, path, nil)
		if err != nil {
			return nil, err
		}
		var batch []*ghRemoteComment
		if err := decodeJSON(status, data, &batch); err != nil {
			return nil, err
		}
		for _, cm := range batch {
			rc := &RemoteComment{ID: strconv.Itoa(cm.ID), Body: cm.Body, CreatedAt: cm.CreatedAt}
			if cm.User != nil {
				rc.Author = cm.User.Login
			}
			all = append(all, rc)
		}
		if len(batch) < 100 {
			return all, nil
		}
	}
}

// Create POSTs a new issue.
func (g *GitHubRemote) Create(ctx context.Context, repo string, p Payload) (*RemoteIssue, error) {
	body := map[string]any{
		"title":  p.Title,
		"body":   p.Body,
		"labels": p.Labels,
	}
	if p.Assignee != "" {
		body["assignees"] = []string{p.Assignee}
	}
	status, data, _, err := g.c.request(ctx, http.MethodPost, "/repos/"+repo+"/issues", body)
	if err != nil {
		return nil, err
	}
	var out ghRemoteIssue
	if err := decodeJSON(status, data, &out); err != nil {
		return nil, err
	}
	return out.neutral(), nil
}

// Update PATCHes an existing issue. state, title, body, labels and assignee
// are all set so a single call fully mirrors the local issue.
func (g *GitHubRemote) Update(ctx context.Context, repo string, number int, p Payload) (*RemoteIssue, error) {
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
	status, data, _, err := g.c.request(ctx, http.MethodPatch, path, body)
	if err != nil {
		return nil, err
	}
	var out ghRemoteIssue
	if err := decodeJSON(status, data, &out); err != nil {
		return nil, err
	}
	return out.neutral(), nil
}

// CreateComment POSTs one comment body.
func (g *GitHubRemote) CreateComment(ctx context.Context, repo string, number int, body string) error {
	path := fmt.Sprintf("/repos/%s/issues/%d/comments", repo, number)
	status, data, _, err := g.c.request(ctx, http.MethodPost, path, map[string]string{"body": body})
	if err != nil {
		return err
	}
	var out struct{}
	return decodeJSON(status, data, &out)
}

// AddSubIssue links childID (the child issue's REST id) under parentNumber
// via the documented sub-issues endpoint. An already-linked child surfaces as
// KindAlreadyLinked; the apply policy treats that as a no-op success.
func (g *GitHubRemote) AddSubIssue(ctx context.Context, repo string, parentNumber, childID int) error {
	path := fmt.Sprintf("/repos/%s/issues/%d/sub_issues", repo, parentNumber)
	status, data, _, err := g.c.request(ctx, http.MethodPost, path, map[string]any{"sub_issue_id": childID})
	if err != nil {
		return err
	}
	var out struct{}
	return decodeJSON(status, data, &out)
}

// ParseRef validates a canonical GitHub issue URL and extracts repo and the
// issue number. ok is false for any URL GitHub does not own, so foreign-repo
// and foreign-provider external_refs are never trusted for identity (M7).
func (g *GitHubRemote) ParseRef(ref string) (string, int, bool) {
	// Only canonical GitHub hosts are mirror-owned: a foreign host is
	// never a valid bleat<->GitHub identity.
	s := strings.TrimSpace(ref)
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
	// Find /issues/<n>; owner/name are the two preceding segments, for
	// both /<owner>/<name>/issues/<n> and /repos/<owner>/<name>/issues/<n>.
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "issues" {
			if n, err := strconv.Atoi(parts[i+1]); err == nil && n > 0 && i >= 2 {
				return strings.ToLower(parts[i-2] + "/" + parts[i-1]), n, true
			}
		}
	}
	return "", 0, false
}

// githubAPIBaseOverride lets tests point the CLI at an httptest server. It is
// read by the CLI's repo/adapter wiring, not by the adapter itself (the
// facade constructor takes the base URL explicitly).
func githubAPIBaseOverride() string {
	return strings.TrimRight(strings.TrimSpace(os.Getenv("BLEAT_GITHUB_API_BASE")), "/")
}
