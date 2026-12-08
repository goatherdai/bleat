package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// ghPayload is the exact content a push mirrors for one issue. Its fields are
// the input to the resume hash, so the hash covers everything a re-push of the
// CONTENT could change. Comments are handled separately (see buildGithubPlan:
// the missing-comment set is folded into the skip decision).
type ghPayload struct {
	Title    string
	Body     string
	Labels   []string
	State    string // "open" | "closed"
	Assignee string
}

// ghActionKind is what the planner decided for one local issue.
type ghActionKind string

const (
	ghCreate ghActionKind = "create"
	ghUpdate ghActionKind = "update"
	ghSkip   ghActionKind = "skip"
)

// ghComment is one comment body ready to POST, marker already appended.
type ghComment struct {
	ID   string
	Body string
}

// ghAction is the planner's decision for one issue: what to do, why, and the
// exact payload / comments that doing it will send. The SAME value drives both
// the dry-run report and the live push (preview-vs-apply parity). RemoteID is
// the remote issue's REST id (needed for sub-issue linking); for create actions
// it is filled in during apply once GitHub assigns it.
type ghAction struct {
	IssueID      string
	Kind         ghActionKind
	Reason       string
	RemoteNumber int
	RemoteID     int
	RemoteURL    string
	Payload      ghPayload
	Hash         string
	Comments     []ghComment // create/update: comments whose marker is absent remotely
	// Degraded marks an update whose comment fetch failed: the comment set is
	// unknown, so the bookmark must NOT record a full hash (the run re-tries).
	Degraded bool
}

// ghPlan is the whole computed plan plus any non-fatal planning warnings.
type ghPlan struct {
	Repo       string
	RepoSource string
	Actions    []ghAction
	Warnings   []string
}

// ghResult is one issue's outcome in an apply report.
type ghResult struct {
	ID              string
	Action          string
	RemoteNumber    int
	RemoteURL       string
	CommentsCreated int
}

// ghApplyReport is the outcome of an apply run.
type ghApplyReport struct {
	Repo            string
	RepoSource      string
	Created         int
	Updated         int
	Skipped         int
	CommentsCreated int
	Results         []ghResult
	Warnings        []string
}

// repoUsageError marks an invalid --repo value so cmdGithub maps it to exit 2
// (the CLI convention for usage/flag errors) rather than a generic exit 1.
type repoUsageError struct{ msg string }

func (e *repoUsageError) Error() string { return e.msg }

// cmdGithub is `bleat github push [--dry-run] [--repo owner/name]`.
func (e *Env) cmdGithub(f *flags, operands []string) int {
	if len(operands) == 0 || operands[0] != "push" {
		return e.usagef("usage: bleat github push [--dry-run] [--repo owner/name]")
	}
	repo, source, err := resolveGitHubRepo(f.last("repo"), e.Store.Dir, e.Cwd)
	if err != nil {
		var ue *repoUsageError
		if errors.As(err, &ue) {
			return e.usagef("%s", ue.msg)
		}
		return e.fail(err)
	}
	token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GH_TOKEN"))
	}
	if token == "" {
		return e.failf("no GitHub token: set GITHUB_TOKEN or GH_TOKEN")
	}

	// Merged read: Index() folds in the canonical store when this store is
	// canonical-managed, so canonical-only issues are planned too (the merged
	// slice is sorted by id; file-only stores see exactly the local read).
	// byID shares ix.Issues' pointers, so saveSync's in-place bookmark updates
	// stay visible to the second pass's remoteNumberForSync.
	ix, err := e.Store.Index()
	if err != nil {
		return e.fail(err)
	}
	issues := ix.Issues
	byID := make(map[string]*store.Issue, len(issues))
	for _, i := range issues {
		byID[i.ID] = i
	}

	ctx := context.Background()
	c := newGHClient(token, githubAPIBase())

	remotes, err := fetchRemoteIndex(ctx, c, repo)
	if err != nil {
		return e.fail(err)
	}
	plan := buildGithubPlan(ctx, issues, ix, remotes, c, repo)
	plan.RepoSource = source

	if f.truthy("dry-run") {
		if e.json {
			e.printJSON(renderDryRunJSON(plan))
		} else {
			e.renderDryRunHuman(plan)
		}
		return 0
	}

	// Bookmarks are written through WriteStore (the canonical clone when
	// canonical-managed, else the local store) so the dev checkout stays clean,
	// then committed there — the same one-commit-per-mutation rule as every
	// other write verb. Outside a git repo the commit is a no-op.
	ws, err := e.Store.WriteStore()
	if err != nil {
		return e.fail(err)
	}
	rep, err := applyPlan(ctx, plan, ix, byID, ws, c)
	if err != nil {
		return e.fail(err)
	}
	if code := e.commitWrite("bleat: github push"); code != 0 {
		return code
	}

	if e.json {
		e.printJSON(renderApplyJSON(rep))
	} else {
		e.renderApplyHuman(rep)
	}
	return 0
}

// resolveGitHubRepo resolves owner/name from --repo, else from the store's
// repository root (the parent of .issues/), else from the working dir as a last
// resort. It never shells out to gh; only git (read-only) is consulted. The
// returned source string is surfaced in the report so the caller knows where the
// repo came from.
func resolveGitHubRepo(flagRepo, storeDir, cwd string) (repo, source string, err error) {
	if r := strings.TrimSpace(flagRepo); r != "" {
		if n, ok := normalizeRepo(r); ok {
			return n, "flag --repo", nil
		}
		return "", "", &repoUsageError{fmt.Sprintf("invalid --repo %q: expected owner/name", r)}
	}
	type cand struct{ dir, label string }
	var cands []cand
	if storeDir != "" {
		cands = append(cands, cand{filepath.Dir(storeDir), "git remote (store root)"})
	}
	if cwd != "" {
		cands = append(cands, cand{cwd, "git remote (working dir)"})
	}
	for _, cd := range cands {
		if r, ok := gitOrigin(cd.dir); ok {
			return r, cd.label, nil
		}
	}
	return "", "", fmt.Errorf("no --repo given and no git remote origin found (pass --repo owner/name)")
}

// gitOrigin reads owner/name from `git remote get-url origin` in dir.
func gitOrigin(dir string) (string, bool) {
	out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", false
	}
	return parseRepoFromURL(string(out))
}

// normalizeRepo returns the canonical owner/name for s, stripping a trailing
// ".git" from the name segment (owner/name.git → owner/name). ok is false when s
// is not a single owner/name pair.
func normalizeRepo(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if strings.ContainsAny(s, " \t") {
		return "", false
	}
	parts := strings.Split(s, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", false
	}
	name := strings.TrimSuffix(parts[1], ".git")
	if name == "" {
		return "", false
	}
	return parts[0] + "/" + name, true
}

// parseRepoFromURL extracts owner/name from https and ssh remote URL forms.
func parseRepoFromURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	// scp-like: git@github.com:owner/name.git
	if i := strings.Index(s, "@"); i >= 0 {
		if j := strings.Index(s, ":"); j > i {
			hostPath := s[j+1:]
			return cleanOwnerName(hostPath)
		}
	}
	// scheme forms: https://host/owner/name(.git), ssh://git@host/owner/name
	if i := strings.Index(s, "://"); i >= 0 {
		rest := s[i+3:]
		if j := strings.Index(rest, "/"); j >= 0 {
			return cleanOwnerName(rest[j+1:])
		}
		return "", false
	}
	// bare owner/name
	return cleanOwnerName(s)
}

func cleanOwnerName(p string) (string, bool) {
	p = strings.TrimSuffix(strings.TrimSpace(p), ".git")
	p = strings.Trim(p, "/")
	parts := strings.Split(p, "/")
	if len(parts) < 2 {
		return "", false
	}
	owner, name := parts[len(parts)-2], parts[len(parts)-1]
	if owner == "" || name == "" {
		return "", false
	}
	return owner + "/" + name, true
}

// remoteIndex indexes fetched remote issues for local→remote matching.
type remoteIndex struct {
	byMarker map[string]*ghRemoteIssue
	byNumber map[int]*ghRemoteIssue
	byURL    map[string]*ghRemoteIssue
}

func fetchRemoteIndex(ctx context.Context, c *ghClient, repo string) (*remoteIndex, error) {
	remotes, err := c.listIssues(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("fetching repository issues: %w", err)
	}
	idx := &remoteIndex{
		byMarker: map[string]*ghRemoteIssue{},
		byNumber: map[int]*ghRemoteIssue{},
		byURL:    map[string]*ghRemoteIssue{},
	}
	for _, r := range remotes {
		if r.PullRequest != nil {
			continue // the issues endpoint also returns PRs; they are not issues
		}
		idx.byNumber[r.Number] = r
		if r.HTMLURL != "" {
			idx.byURL[canonicalURL(r.HTMLURL)] = r
		}
		for _, id := range markersIn(r.Body) {
			if _, ok := idx.byMarker[id]; !ok {
				idx.byMarker[id] = r
			}
		}
	}
	return idx, nil
}

// canonicalURL normalizes a URL for exact comparison (trailing slash, .git).
func canonicalURL(u string) string {
	return strings.TrimSuffix(strings.TrimRight(u, "/"), ".git")
}

// match resolves the remote issue for a local one: first by our embedded body
// marker (unambiguous — it is an id this mirror owns), then by an external_ref
// that provably points into the TARGET repository. A foreign-repo external_ref
// (the migration corpus has many) is NEVER trusted, so a local issue carrying
// one is created fresh rather than PATCHing someone else's issue.
func (idx *remoteIndex) match(repo string, i *store.Issue) *ghRemoteIssue {
	if r, ok := idx.byMarker[i.ID]; ok {
		return r
	}
	if i.ExternalRef != "" {
		if ownerRepo, number, ok := parseIssueRef(i.ExternalRef); ok &&
			strings.EqualFold(ownerRepo, repo) {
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

// buildGithubPlan is the ONE planner. It decides create/update/skip per issue
// and captures the exact payload and comment set each action will apply, so a
// dry run and a live push cannot drift.
//
// The skip decision folds in the local COMMENT set: even when the content hash
// matches, a matched issue is promoted to update if any local comment marker is
// missing remotely. Otherwise a comment added after a push would never mirror.
func buildGithubPlan(ctx context.Context, issues []*store.Issue, ix *store.Index, remotes *remoteIndex, c *ghClient, repo string) *ghPlan {
	plan := &ghPlan{Repo: repo}
	for _, i := range issues {
		if strings.TrimSpace(i.Title) == "" {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s: empty title — skipped (GitHub requires a title)", i.ID))
			plan.Actions = append(plan.Actions, ghAction{IssueID: i.ID, Kind: ghSkip, Reason: "empty title"})
			continue
		}
		p := composePayload(i, ix)
		hash := payloadHash(p)
		remote := remotes.match(repo, i)
		if remote == nil {
			if i.ExternalRef != "" {
				plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s: external_ref %q is not an issue in %s — creating a new issue", i.ID, i.ExternalRef, repo))
			}
			plan.Actions = append(plan.Actions, ghAction{
				IssueID:  i.ID,
				Kind:     ghCreate,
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
		// a force-update for THIS issue (with a warning) rather than aborting the
		// whole push; the next successful run re-evaluates the comment set.
		var missing []ghComment
		fetchFailed := false
		if len(i.Comments) > 0 {
			markers, err := c.listCommentMarkers(ctx, repo, remote.Number)
			if err != nil {
				fetchFailed = true
				plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s: could not fetch comments for #%d: %v — planning an update (comment sync deferred)", i.ID, remote.Number, err))
			} else {
				missing = missingComments(i, markers)
			}
		}
		st, hasSync := i.GetSync()
		if hasSync && st.Hash == hash && len(missing) == 0 && !fetchFailed {
			plan.Actions = append(plan.Actions, ghAction{
				IssueID:      i.ID,
				Kind:         ghSkip,
				Reason:       "unchanged since last push",
				RemoteNumber: remote.Number,
				RemoteID:     remote.ID,
				RemoteURL:    remote.HTMLURL,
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
		plan.Actions = append(plan.Actions, ghAction{
			IssueID:      i.ID,
			Kind:         ghUpdate,
			Reason:       reason,
			RemoteNumber: remote.Number,
			RemoteID:     remote.ID,
			RemoteURL:    remote.HTMLURL,
			Payload:      p,
			Hash:         hash,
			Comments:     missing,
			Degraded:     fetchFailed,
		})
	}
	return plan
}

// composePayload builds the exact GitHub field set for one issue.
func composePayload(i *store.Issue, ix *store.Index) ghPayload {
	return ghPayload{
		Title:    i.Title,
		Body:     composeBody(i, ix),
		Labels:   composeLabels(i),
		State:    ghState(i),
		Assignee: strings.TrimSpace(i.Assignee),
	}
}

// composeBody builds the issue body in a STABLE, documented order:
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

// ghState maps bleat status onto GitHub's open/closed states.
func ghState(i *store.Issue) string {
	if i.IsClosed() {
		return "closed"
	}
	return "open"
}

// payloadHash is a sha256 over the composed payload, delimited so distinct
// field boundaries cannot collide. It is the resume/parity hash stored in
// metadata.sync (comments are NOT part of it; they gate separately).
func payloadHash(p ghPayload) string {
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

// remoteNumberForSync returns the mirrored GitHub number for an issue, from its
// metadata.sync bookmark (the ONLY trustworthy source: it is a number this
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

// allComments turns every local comment into a marker-bearing body (used when a
// remote issue does not exist yet, so nothing can already be present).
func allComments(i *store.Issue) []ghComment {
	if len(i.Comments) == 0 {
		return nil
	}
	out := make([]ghComment, 0, len(i.Comments))
	for _, c := range i.Comments {
		out = append(out, ghComment{ID: c.ID, Body: composeComment(c)})
	}
	return out
}

// missingComments keeps only comments whose marker is not already on the remote
// issue — create-missing dedup (comment edits are NOT re-synced in v1).
func missingComments(i *store.Issue, present map[string]bool) []ghComment {
	var out []ghComment
	for _, c := range i.Comments {
		if present[c.ID] {
			continue
		}
		out = append(out, ghComment{ID: c.ID, Body: composeComment(c)})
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

// applyPlan executes a plan. The metadata.sync bookmark is advanced ONLY after
// every sub-write for an issue is confirmed: the close PATCH (for closed
// creates) and all comment POSTs. If any sub-write fails, the issue is saved
// with an EMPTY hash so the next run recomputes it as changed and retries the
// missing writes — partial success is never recorded as fully applied.
func applyPlan(ctx context.Context, plan *ghPlan, ix *store.Index, byID map[string]*store.Issue, st *store.Store, c *ghClient) (*ghApplyReport, error) {
	rep := &ghApplyReport{Repo: plan.Repo, RepoSource: plan.RepoSource, Warnings: append([]string{}, plan.Warnings...)}

	for idx := range plan.Actions {
		a := &plan.Actions[idx]
		iss := byID[a.IssueID]
		switch a.Kind {
		case ghSkip:
			rep.Skipped++
			rep.Results = append(rep.Results, ghResult{ID: a.IssueID, Action: "skipped", RemoteNumber: a.RemoteNumber, RemoteURL: a.RemoteURL})

		case ghCreate:
			remote, warns, err := createWithFallback(ctx, c, plan.Repo, a.Payload)
			rep.Warnings = append(rep.Warnings, warns...)
			if err != nil {
				return rep, fmt.Errorf("creating %s: %w (push is resume-safe: re-run `bleat github push`)", a.IssueID, err)
			}
			a.RemoteID = remote.ID
			url := remote.HTMLURL
			// GitHub's create endpoint always makes an open issue; a closed
			// local issue needs a follow-up PATCH to mirror its state. Its
			// failure must NOT be recorded as applied.
			closeOK := true
			if a.Payload.State == "closed" {
				if _, w2, err := updateWithFallback(ctx, c, plan.Repo, remote.Number, a.Payload); err != nil {
					closeOK = false
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: created #%d but could not set closed state: %v (will retry)", a.IssueID, remote.Number, err))
				} else {
					rep.Warnings = append(rep.Warnings, w2...)
				}
			}
			commented, commentsOK := pushComments(ctx, c, plan.Repo, remote.Number, a.Comments, &rep.Warnings)
			rep.CommentsCreated += commented
			if err := saveSync(st, iss, plan.Repo, url, a.Hash, remote.Number, closeOK && commentsOK); err != nil {
				return rep, err
			}
			rep.Created++
			rep.Results = append(rep.Results, ghResult{ID: a.IssueID, Action: "created", RemoteNumber: remote.Number, RemoteURL: url, CommentsCreated: commented})

		case ghUpdate:
			remote, warns, err := updateWithFallback(ctx, c, plan.Repo, a.RemoteNumber, a.Payload)
			rep.Warnings = append(rep.Warnings, warns...)
			if err != nil {
				return rep, fmt.Errorf("updating %s (#%d): %w (push is resume-safe: re-run `bleat github push`)", a.IssueID, a.RemoteNumber, err)
			}
			a.RemoteID = remote.ID
			url := remote.HTMLURL
			if url == "" {
				url = a.RemoteURL
			}
			commented, commentsOK := pushComments(ctx, c, plan.Repo, remote.Number, a.Comments, &rep.Warnings)
			rep.CommentsCreated += commented
			// A degraded update (comment fetch failed) has an UNKNOWN comment set:
			// never record a full hash, or the deferred comments would be skipped
			// forever. An empty hash forces the next run to reconcile via re-fetch.
			if err := saveSync(st, iss, plan.Repo, url, a.Hash, remote.Number, commentsOK && !a.Degraded); err != nil {
				return rep, err
			}
			rep.Updated++
			rep.Results = append(rep.Results, ghResult{ID: a.IssueID, Action: "updated", RemoteNumber: remote.Number, RemoteURL: url, CommentsCreated: commented})
		}
	}

	// Second pass: link parent-child edges as GitHub sub-issues now that every
	// mirrored issue has a remote id. This covers skipped issues too — an issue
	// whose parent became mirrored after it was first pushed still gets linked.
	// Best-effort: every failure is a warning, never a push failure.
	for idx := range plan.Actions {
		a := &plan.Actions[idx]
		if a.RemoteID == 0 {
			continue
		}
		iss := byID[a.IssueID]
		for _, d := range iss.Dependencies {
			if d.Type != store.DepParent || d.DependsOnID == iss.ID {
				continue
			}
			parentNum := remoteNumberForSync(ix, d.DependsOnID)
			if parentNum == 0 {
				// Only warn for issues we actually touched this run; a skipped
				// issue with an unmirrored parent would otherwise warn forever.
				if a.Kind != ghSkip {
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: parent %s is not mirrored yet — sub-issue link skipped", iss.ID, d.DependsOnID))
				}
				continue
			}
			if err := c.addSubIssue(ctx, plan.Repo, parentNum, a.RemoteID); err != nil {
				// Only the "already a sub-issue" / already-linked 422 is a no-op
				// success for this idempotent link; every other 422 is a warning.
				if !isAlreadySubIssue(err) {
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: sub-issue link under #%d failed: %v", iss.ID, parentNum, err))
				}
			}
		}
	}
	return rep, nil
}

// saveSync persists the mirror bookmark. When fully is false — a close PATCH or
// a comment POST did not succeed — the stored hash is left EMPTY so the next run
// recomputes the issue as changed and retries the missing sub-writes instead of
// skipping it forever. ExternalRef + number are always recorded so the remote is
// still matched (no duplicate create).
func saveSync(st *store.Store, iss *store.Issue, repo, url, hash string, number int, fully bool) error {
	iss.ExternalRef = url
	stored := hash
	var base map[string]any
	if fully {
		base = iss.SyncBase()
	} else {
		stored = "" // incomplete sub-writes: force a retry on the next push
	}
	iss.SetSync(store.SyncState{
		Provider: "github",
		Repo:     repo,
		Number:   number,
		Hash:     stored,
		PushedAt: time.Now().UTC().Format(time.RFC3339),
		Base:     base,
	})
	return st.Save(iss)
}

// createWithFallback creates an issue, retrying once without the assignee if
// GitHub rejects it with 422 (an assignee that is not a valid user). The dropped
// assignee becomes a warning, never a failure.
func createWithFallback(ctx context.Context, c *ghClient, repo string, p ghPayload) (*ghRemoteIssue, []string, error) {
	remote, err := c.createIssue(ctx, repo, p)
	if ghIsAssigneeReject(err, p) {
		p.Assignee = ""
		remote, err = c.createIssue(ctx, repo, p)
		if err == nil {
			return remote, []string{"assignee dropped: not a valid GitHub user"}, nil
		}
	}
	return remote, nil, err
}

// updateWithFallback is the update counterpart of createWithFallback.
func updateWithFallback(ctx context.Context, c *ghClient, repo string, number int, p ghPayload) (*ghRemoteIssue, []string, error) {
	remote, err := c.updateIssue(ctx, repo, number, p)
	if ghIsAssigneeReject(err, p) {
		p.Assignee = ""
		remote, err = c.updateIssue(ctx, repo, number, p)
		if err == nil {
			return remote, []string{"assignee dropped: not a valid GitHub user"}, nil
		}
	}
	return remote, nil, err
}

// isAlreadySubIssue reports whether err is the sub-issues endpoint's 422 for an
// ALREADY-linked child — the only 422 that is success for an idempotent link.
// It matches only the documented already-linked phrasings; it CANNOT tell
// "linked under this parent" from "linked under another parent" (both read as
// already-linked), so it is used solely to suppress a redundant warning. Any
// other 422 — including "already at the maximum number of sub-issues" — is a
// real failure the caller warns about.
func isAlreadySubIssue(err error) bool {
	var ge *ghError
	if !errors.As(err, &ge) || ge.Status != 422 {
		return false
	}
	text := ghErrorText(ge)
	return strings.Contains(text, "already linked") ||
		strings.Contains(text, "already a sub-issue") ||
		strings.Contains(text, "already a sub issue") ||
		strings.Contains(text, "already_exists") ||
		strings.Contains(text, "already exists")
}

// ghErrorText lowercases a ghError's message and raw body so a specific 422
// variant can be matched case-insensitively without re-parsing the JSON.
func ghErrorText(ge *ghError) string {
	return strings.ToLower(ge.Message + "\n" + ge.Body)
}

// ghIsAssigneeReject reports whether err is a 422 caused by the assignee field
// specifically (an assignee that is not a valid GitHub user). A 422 about
// anything else must NOT clear a valid assignee via the retry.
func ghIsAssigneeReject(err error, p ghPayload) bool {
	if p.Assignee == "" || err == nil {
		return false
	}
	var ge *ghError
	if !errors.As(err, &ge) || ge.Status != 422 {
		return false
	}
	return strings.Contains(ghErrorText(ge), "assignee")
}

// pushComments POSTs each marker-bearing comment, returning how many actually
// succeeded and whether every one did. A comment failure is a warning, not a
// push failure, but it clears the "fully applied" flag so the run retries.
func pushComments(ctx context.Context, c *ghClient, repo string, number int, comments []ghComment, warns *[]string) (created int, allOK bool) {
	allOK = true
	for _, cm := range comments {
		if err := c.createComment(ctx, repo, number, cm.Body); err != nil {
			*warns = append(*warns, fmt.Sprintf("#%d: comment %s failed: %v", number, cm.ID, err))
			allOK = false
			continue
		}
		created++
	}
	return created, allOK
}

// --- rendering -------------------------------------------------------------

// renderDryRunJSON renders the dry-run census. Keys are alphabetical (the
// repo's envelope rule via map marshaling), and nothing here writes anywhere.
func renderDryRunJSON(plan *ghPlan) string {
	create, update, skip, comments := planCounts(plan)
	actions := make([]map[string]any, 0, len(plan.Actions))
	for _, a := range plan.Actions {
		actions = append(actions, actionJSON(a))
	}
	return marshalEnvelope(map[string]any{
		"dry_run":       true,
		"repo":          plan.Repo,
		"repo_source":   plan.RepoSource,
		"would_create":  create,
		"would_update":  update,
		"would_skip":    skip,
		"would_comment": comments,
		"actions":       actions,
		"warnings":      nonNilStrings(plan.Warnings),
	})
}

// renderApplyJSON renders the apply report.
func renderApplyJSON(rep *ghApplyReport) string {
	results := make([]map[string]any, 0, len(rep.Results))
	for _, r := range rep.Results {
		results = append(results, resultJSON(r))
	}
	return marshalEnvelope(map[string]any{
		"repo":             rep.Repo,
		"repo_source":      rep.RepoSource,
		"created":          rep.Created,
		"updated":          rep.Updated,
		"skipped":          rep.Skipped,
		"comments_created": rep.CommentsCreated,
		"results":          results,
		"warnings":         nonNilStrings(rep.Warnings),
	})
}

func actionJSON(a ghAction) map[string]any {
	m := map[string]any{
		"id":     a.IssueID,
		"action": string(a.Kind),
		"reason": a.Reason,
	}
	if a.RemoteNumber != 0 {
		m["remote_number"] = a.RemoteNumber
	}
	if a.RemoteURL != "" {
		m["remote_url"] = a.RemoteURL
	}
	if len(a.Comments) > 0 {
		m["comments"] = len(a.Comments)
	}
	return m
}

func resultJSON(r ghResult) map[string]any {
	m := map[string]any{
		"id":     r.ID,
		"action": r.Action,
	}
	if r.RemoteNumber != 0 {
		m["remote_number"] = r.RemoteNumber
	}
	if r.RemoteURL != "" {
		m["remote_url"] = r.RemoteURL
	}
	if r.CommentsCreated > 0 {
		m["comments_created"] = r.CommentsCreated
	}
	return m
}

func planCounts(plan *ghPlan) (create, update, skip, comments int) {
	for _, a := range plan.Actions {
		switch a.Kind {
		case ghCreate:
			create++
		case ghUpdate:
			update++
		case ghSkip:
			skip++
		}
		comments += len(a.Comments)
	}
	return
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// marshalEnvelope encodes a map as compact JSON with sorted keys and no HTML
// escaping, matching the repo's deterministic envelope style.
func marshalEnvelope(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "{}"
	}
	return strings.TrimRight(buf.String(), "\n")
}

// renderDryRunHuman writes the dry-run RESULT summary to stdout (the repo
// convention: results on stdout, hints/warnings on stderr).
func (e *Env) renderDryRunHuman(plan *ghPlan) {
	create, update, skip, comments := planCounts(plan)
	e.printf("github push --dry-run → %s (source: %s): would create %d, update %d, skip %d, comment %d\n",
		plan.Repo, plan.RepoSource, create, update, skip, comments)
	for _, w := range plan.Warnings {
		fmt.Fprintf(e.Stderr, "warning: %s\n", w)
	}
}

// renderApplyHuman writes the apply RESULT summary to stdout (warnings stderr).
func (e *Env) renderApplyHuman(rep *ghApplyReport) {
	e.printf("github push → %s (source: %s): created %d, updated %d, skipped %d, comments %d\n",
		rep.Repo, rep.RepoSource, rep.Created, rep.Updated, rep.Skipped, rep.CommentsCreated)
	for _, w := range rep.Warnings {
		fmt.Fprintf(e.Stderr, "warning: %s\n", w)
	}
}
