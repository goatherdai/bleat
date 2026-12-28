package remotesync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	"github.com/goatherdai/bleat/internal/store"
)

// ActionKind is what the planner decided for one local issue.
type ActionKind string

const (
	ActionCreate ActionKind = "create"
	ActionUpdate ActionKind = "update"
	ActionSkip   ActionKind = "skip"
)

// PushComment is one comment body ready to POST, marker already appended.
type PushComment struct {
	ID   string
	Body string
}

// PushAction is the planner's decision for one issue: what to do, why, and the
// exact payload / comments that doing it will send. The SAME value drives both
// the dry-run report and the live push (preview-vs-apply parity). RemoteID is
// the remote issue's backend-stable id (needed for sub-issue linking); for
// create actions it is filled in during apply once the backend assigns it.
type PushAction struct {
	IssueID      string
	Kind         ActionKind
	Reason       string
	RemoteNumber int
	RemoteID     int
	RemoteURL    string
	Payload      Payload
	Hash         string
	Comments     []PushComment // create/update: comments whose marker is absent remotely
	// Degraded marks an update whose comment fetch failed: the comment set
	// is unknown, so the bookmark must NOT record a full hash (the run
	// re-tries).
	Degraded bool
}

// PushPlan is the whole computed plan plus any non-fatal planning warnings.
type PushPlan struct {
	Repo       string
	RepoSource string // set by the caller (CLI: where --repo came from)
	Actions    []PushAction
	Warnings   []string
}

// PushResult is one issue's outcome in an apply report.
type PushResult struct {
	ID              string
	Action          string
	RemoteNumber    int
	RemoteURL       string
	CommentsCreated int
}

// PushReport is the outcome of an apply run.
type PushReport struct {
	Repo            string
	RepoSource      string
	Created         int
	Updated         int
	Skipped         int
	CommentsCreated int
	Results         []PushResult
	Warnings        []string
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

// canonicalURL normalizes a URL for exact comparison (trailing slash, .git).
func canonicalURL(u string) string {
	return strings.TrimSuffix(strings.TrimRight(u, "/"), ".git")
}

// remoteIndex indexes fetched remote issues for local→remote matching.
type remoteIndex struct {
	rem      Remote
	repo     string
	byMarker map[string]*RemoteIssue
	byNumber map[int]*RemoteIssue
	byURL    map[string]*RemoteIssue
}

// fetchRemoteIndex lists the remote once and indexes it.
func fetchRemoteIndex(ctx context.Context, rem Remote, repo string) (*remoteIndex, error) {
	remotes, err := rem.List(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("fetching repository issues: %w", err)
	}
	idx := &remoteIndex{
		rem:      rem,
		repo:     repo,
		byMarker: map[string]*RemoteIssue{},
		byNumber: map[int]*RemoteIssue{},
		byURL:    map[string]*RemoteIssue{},
	}
	for _, r := range remotes {
		if r.IsPullRequest {
			continue // excluded by the adapter too; belt and braces
		}
		idx.byNumber[r.Number] = r
		if r.URL != "" {
			idx.byURL[canonicalURL(r.URL)] = r
		}
		for _, id := range markersIn(r.Body) {
			if _, ok := idx.byMarker[id]; !ok {
				idx.byMarker[id] = r
			}
		}
	}
	return idx, nil
}

// match resolves the remote issue for a local one: first by our embedded body
// marker (unambiguous — it is an id this mirror owns), then by an external_ref
// that the backend claims as an issue in the TARGET repository. A
// foreign-repo external_ref (the migration corpus has many) is NEVER trusted,
// so a local issue carrying one is created fresh rather than PATCHing someone
// else's issue.
func (idx *remoteIndex) match(i *store.Issue) *RemoteIssue {
	if r, ok := idx.byMarker[i.ID]; ok {
		return r
	}
	if i.ExternalRef != "" {
		if ownerRepo, number, ok := idx.rem.ParseRef(i.ExternalRef); ok &&
			strings.EqualFold(ownerRepo, idx.repo) {
			if r, ok := idx.byURL[canonicalURL(i.ExternalRef)]; ok {
				return r
			}
			if r, ok := idx.byNumber[number]; ok {
				return r
			}
		}
	}
	return nil
}

// PlanPush is the ONE push planner. It decides create/update/skip per issue
// and captures the exact payload and comment set each action will apply, so a
// dry run and a live push cannot drift. It reads the store (a fresh Index) and
// the remote; it writes NEITHER — the plan is the only artifact.
//
// The skip decision folds in the local COMMENT set: even when the content
// hash matches, a matched issue is promoted to update if any local comment
// marker is missing remotely. Otherwise a comment added after a push would
// never mirror.
func PlanPush(ctx context.Context, st *store.Store, rem Remote, repo string) (*PushPlan, error) {
	ix, err := st.Index()
	if err != nil {
		return nil, err
	}
	return planPush(ctx, ix, rem, repo)
}

// planPush plans over a caller-supplied index (the CLI reuses its own read).
func planPush(ctx context.Context, ix *store.Index, rem Remote, repo string) (*PushPlan, error) {
	remotes, err := fetchRemoteIndex(ctx, rem, repo)
	if err != nil {
		return nil, err
	}
	plan := &PushPlan{Repo: repo}
	for _, i := range ix.Issues {
		if strings.TrimSpace(i.Title) == "" {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s: empty title — skipped (GitHub requires a title)", i.ID))
			plan.Actions = append(plan.Actions, PushAction{IssueID: i.ID, Kind: ActionSkip, Reason: "empty title"})
			continue
		}
		p := composePayload(i, ix)
		hash := payloadHash(p)
		remote := remotes.match(i)
		if remote == nil {
			if i.ExternalRef != "" {
				plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s: external_ref %q is not an issue in %s — creating a new issue", i.ID, i.ExternalRef, repo))
			}
			plan.Actions = append(plan.Actions, PushAction{
				IssueID:  i.ID,
				Kind:     ActionCreate,
				Reason:   "no matching remote issue",
				Payload:  p,
				Hash:     hash,
				Comments: allComments(i),
			})
			continue
		}
		// Fetch the markers already on the matched issue so the content hash is
		// never the sole skip signal: a missing comment must still be pushed.
		// Skip the fetch entirely when the local issue has no comments — its
		// missing set is empty regardless. A transient fetch failure degrades to
		// a force-update for THIS issue (with a warning) rather than aborting
		// the whole push; the next successful run re-evaluates the comment set.
		var missing []PushComment
		fetchFailed := false
		if len(i.Comments) > 0 {
			present, err := commentMarkers(ctx, rem, repo, remote.Number)
			if err != nil {
				fetchFailed = true
				plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s: could not fetch comments for #%d: %v — planning an update (comment sync deferred)", i.ID, remote.Number, err))
			} else {
				missing = missingComments(i, present)
			}
		}
		st, hasSync := i.GetSync()
		if hasSync && st.Hash == hash && len(missing) == 0 && !fetchFailed {
			plan.Actions = append(plan.Actions, PushAction{
				IssueID:      i.ID,
				Kind:         ActionSkip,
				Reason:       "unchanged since last push",
				RemoteNumber: remote.Number,
				RemoteID:     remote.ID,
				RemoteURL:    remote.URL,
				Payload:      p,
				Hash:         hash,
			})
			continue
		}
		reason := "content changed"
		switch {
		case fetchFailed:
			reason = "comment fetch failed"
		case hasSync && st.Hash == hash:
			reason = "new comments"
		}
		plan.Actions = append(plan.Actions, PushAction{
			IssueID:      i.ID,
			Kind:         ActionUpdate,
			Reason:       reason,
			RemoteNumber: remote.Number,
			RemoteID:     remote.ID,
			RemoteURL:    remote.URL,
			Payload:      p,
			Hash:         hash,
			Comments:     missing,
			Degraded:     fetchFailed,
		})
	}
	return plan, nil
}

// commentMarkers returns the set of bleat comment-id markers already present
// on one remote issue, for create-missing dedup.
func commentMarkers(ctx context.Context, rem Remote, repo string, number int) (map[string]bool, error) {
	comments, err := rem.ListComments(ctx, repo, number)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, cm := range comments {
		for _, id := range markersIn(cm.Body) {
			seen[id] = true
		}
	}
	return seen, nil
}

// composePayload builds the exact remote field set for one issue.
func composePayload(i *store.Issue, ix *store.Index) Payload {
	return Payload{
		Title:    i.Title,
		Body:     composeBody(i, ix),
		Labels:   composeLabels(i),
		State:    remoteState(i),
		Assignee: strings.TrimSpace(i.Assignee),
	}
}

// composeBody builds the remote issue body in a STABLE, documented order:
//
//  1. description (verbatim)
//  2. "## Design" section (design)
//  3. "## Acceptance Criteria" section (acceptance_criteria)
//  4. "## Close Reason" section (close_reason, closed issues only)
//  5. one "Blocked by #N" (or "Blocked by <bleat-id>") line per blocks dep
//  6. the bleat marker footer, LAST
//
// Steps are joined by a blank line; absent parts are omitted. The marker is
// always the final part so matching never confuses it with real content.
func composeBody(i *store.Issue, ix *store.Index) string {
	var parts []string
	if s := strings.TrimSpace(i.Description); s != "" {
		parts = append(parts, s)
	}
	if s := strings.TrimSpace(i.Design); s != "" {
		parts = append(parts, "## Design\n\n"+s)
	}
	if s := strings.TrimSpace(i.Acceptance); s != "" {
		parts = append(parts, "## Acceptance Criteria\n\n"+s)
	}
	if i.IsClosed() {
		if s := strings.TrimSpace(i.CloseReason); s != "" {
			parts = append(parts, "## Close Reason\n\n"+s)
		}
	}
	var blocked []string
	for _, d := range i.Dependencies {
		if d.Type != store.DepBlocks || d.DependsOnID == i.ID {
			continue
		}
		if n := remoteNumberForSync(ix, d.DependsOnID); n > 0 {
			blocked = append(blocked, fmt.Sprintf("Blocked by #%d", n))
		} else {
			blocked = append(blocked, fmt.Sprintf("Blocked by %s", d.DependsOnID))
		}
	}
	if len(blocked) > 0 {
		parts = append(parts, strings.Join(blocked, "\n"))
	}
	parts = append(parts, marker(i.ID))
	return strings.Join(parts, "\n\n")
}

// composeLabels is the local label set minus normalized-away state labels
// (NormalizeLabels already drops priority::/type:: ones), plus type/priority
// vocabulary labels. De-duplicated and deterministic.
func composeLabels(i *store.Issue) []string {
	seen := map[string]bool{}
	var out []string
	add := func(l string) {
		l = strings.TrimSpace(l)
		if l == "" || seen[l] {
			return
		}
		seen[l] = true
		out = append(out, l)
	}
	for _, l := range store.NormalizeLabels(i.Labels) {
		add(l)
	}
	if strings.TrimSpace(i.IssueType) != "" {
		add("type:" + i.IssueType)
	}
	add(fmt.Sprintf("priority:%d", i.Priority))
	if out == nil {
		out = []string{}
	}
	return out
}

// remoteState maps bleat status onto the remote open/closed states.
func remoteState(i *store.Issue) string {
	if i.IsClosed() {
		return "closed"
	}
	return "open"
}

// payloadHash is a sha256 over the composed payload, delimited so distinct
// field boundaries cannot collide. It is the resume/parity hash stored in
// metadata.sync (comments are NOT part of it; they gate separately).
func payloadHash(p Payload) string {
	h := sha256.New()
	h.Write([]byte(p.Title))
	h.Write([]byte{0})
	h.Write([]byte(p.Body))
	h.Write([]byte{0})
	h.Write([]byte(strings.Join(p.Labels, "\x01")))
	h.Write([]byte{0})
	h.Write([]byte(p.State))
	h.Write([]byte{0})
	h.Write([]byte(p.Assignee))
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// remoteNumberForSync returns the mirrored remote number for an issue, from
// its metadata.sync bookmark (the ONLY trustworthy source: it is a number this
// repository's mirror owns). A foreign external_ref is never used here.
func remoteNumberForSync(ix *store.Index, id string) int {
	i, ok := ix.Get(id)
	if !ok {
		return 0
	}
	if st, ok := i.GetSync(); ok && st.Number > 0 {
		return st.Number
	}
	return 0
}

// allComments turns every local comment into a marker-bearing body (used when
// a remote issue does not exist yet, so nothing can already be present).
func allComments(i *store.Issue) []PushComment {
	if len(i.Comments) == 0 {
		return nil
	}
	out := make([]PushComment, 0, len(i.Comments))
	for _, c := range i.Comments {
		out = append(out, PushComment{ID: c.ID, Body: composeComment(c)})
	}
	return out
}

// missingComments keeps only comments whose marker is not already on the
// remote issue — create-missing dedup (comment edits are NOT re-synced in
// v1). Comments PULLED from the remote (recorded in metadata.sync.pulled)
// are skipped too: the remote already holds them, unmarked, and re-posting
// would duplicate them.
func missingComments(i *store.Issue, present map[string]bool) []PushComment {
	pulled := pulledCommentIDs(i)
	var out []PushComment
	for _, c := range i.Comments {
		if present[c.ID] || pulled[c.ID] {
			continue
		}
		out = append(out, PushComment{ID: c.ID, Body: composeComment(c)})
	}
	return out
}

// pulledCommentIDs returns the LOCAL comment ids that were pulled from the
// remote (the values of metadata.sync.pulled).
func pulledCommentIDs(i *store.Issue) map[string]bool {
	out := map[string]bool{}
	if sy, ok := i.GetSync(); ok {
		for _, localID := range sy.Pulled {
			out[localID] = true
		}
	}
	return out
}

// composeComment renders one comment body: its text, then the marker footer.
func composeComment(c store.Comment) string {
	if strings.TrimSpace(c.Text) == "" {
		return marker(c.ID)
	}
	return strings.TrimSpace(c.Text) + "\n\n" + marker(c.ID)
}
