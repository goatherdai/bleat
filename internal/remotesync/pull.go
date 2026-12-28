package remotesync

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// Pull planning (M7/2, docs/DESIGN.md "GitHub sync — M7 two-way pull").
//
// PlanPull reads the store and the remote and computes, WITHOUT WRITING
// ANYWHERE, the exact reconciliation it would apply: per-issue 3-way field
// merges against the last-pushed base snapshot, adoption (mint) of
// remote-only issues, create-missing comment adoption, and the per-field
// conflicts that would force an atomic abort. The same plan drives dry-run
// and apply (preview-vs-apply parity).

// PullActionKind is the planner's decision for one remote issue.
type PullActionKind string

const (
	PullCreate PullActionKind = "create" // adopt a remote-only issue into bleat
	PullUpdate PullActionKind = "update" // merge remote changes into a local issue
	PullSkip   PullActionKind = "skip"
)

// FieldConflict is one field where local and remote both changed since the
// base snapshot in different ways. Base is nil when no base snapshot exists
// (pre-M7 bookmark) — the conflict is then not auto-resolvable.
type FieldConflict struct {
	ID     string // bleat issue id
	Field  string // base-snapshot key: title, description, design, ...
	Local  any
	Remote any
	Base   any
}

// PullComment is one remote comment the plan would adopt into bleat:
// the backend comment id (for the pulled map) plus the exact local comment
// to append (id pre-minted so dry-run and apply agree).
type PullComment struct {
	RemoteID string
	Comment  store.Comment
}

// PullAction is the planner's decision for one remote issue. Merged is the
// EXACT post-apply issue (a copy of local with merged fields applied and
// adopted comments appended); apply saves it verbatim. Conflicts non-empty
// means apply must abort atomically. Advance tells apply whether the mirror
// already holds the merged content (advance hash+base to the merged state)
// or a local change is still pending a push (leave the last-push facts).
type PullAction struct {
	IssueID      string
	Kind         PullActionKind
	Reason       string
	RemoteNumber int
	RemoteURL    string
	Merged       *store.Issue
	Comments     []PullComment
	Conflicts    []FieldConflict
	Advance      bool
}

// PullPlan is the whole computed pull plus flattened conflicts and warnings.
type PullPlan struct {
	Repo       string
	RepoSource string
	Actions    []PullAction
	Conflicts  []FieldConflict
	Warnings   []string
}

// HasConflicts reports whether applying this plan would abort.
func (p *PullPlan) HasConflicts() bool { return len(p.Conflicts) > 0 }

// PlanPull computes the pull plan for repo. It writes nothing — not the
// store, not the remote.
func PlanPull(ctx context.Context, st *store.Store, rem Remote, repo string) (*PullPlan, error) {
	ix, err := st.Index()
	if err != nil {
		return nil, err
	}
	remotes, err := rem.List(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("fetching repository issues: %w", err)
	}
	cfg, err := st.Config()
	if err != nil {
		return nil, err
	}
	prefix := cfg.Prefix
	if prefix == "" {
		prefix = "bleat"
	}

	// Local side indexes: by id, by mirror-owned bookmark (this repo only),
	// and by external_ref (parsed + repo-gated).
	byID := map[string]*store.Issue{}
	byBook := map[int]*store.Issue{}
	byRef := map[string]*store.Issue{}
	for _, i := range ix.Issues {
		byID[i.ID] = i
		if sy, ok := i.GetSync(); ok && sy.Number > 0 && (sy.Repo == "" || strings.EqualFold(sy.Repo, repo)) {
			if _, dup := byBook[sy.Number]; !dup {
				byBook[sy.Number] = i
			}
		}
		if i.ExternalRef != "" {
			if ownerRepo, number, ok := rem.ParseRef(i.ExternalRef); ok && strings.EqualFold(ownerRepo, repo) {
				key := strings.ToLower(ownerRepo) + "#" + strconv.Itoa(number)
				if _, dup := byRef[key]; !dup {
					byRef[key] = i
				}
			}
		}
	}

	// Deterministic order: remotes by number, then unmatched-bookmark locals
	// by id. PRs are excluded by the adapter; locked issues are planned as
	// skips with a warning.
	sorted := append([]*RemoteIssue(nil), remotes...)
	sort.Slice(sorted, func(a, b int) bool { return sorted[a].Number < sorted[b].Number })

	plan := &PullPlan{Repo: repo}
	matched := map[string]bool{}  // local ids already planned
	seenNumbers := map[int]bool{} // remote numbers present in the repo
	for _, r := range sorted {
		seenNumbers[r.Number] = true
		if r.Locked {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("#%d: locked on the remote — skipped", r.Number))
			plan.Actions = append(plan.Actions, PullAction{
				IssueID: "", Kind: PullSkip, Reason: "locked",
				RemoteNumber: r.Number, RemoteURL: r.URL,
			})
			continue
		}
		local := matchLocal(r, byID, byBook, byRef, strings.ToLower(repo))
		if local == nil {
			a, err := planAdopt(ctx, st, rem, repo, prefix, r, &plan.Warnings)
			if err != nil {
				return nil, err
			}
			plan.Actions = append(plan.Actions, *a)
			continue
		}
		matched[local.ID] = true
		a := planMerge(ctx, ix, rem, repo, local, r, &plan.Warnings)
		plan.Actions = append(plan.Actions, a)
	}

	// Bookmarked locals whose remote is gone: deleted or transferred out of
	// the repo. Warn + skip; nothing is written either way.
	var orphaned []string
	for n, i := range byBook {
		if !seenNumbers[n] && !matched[i.ID] {
			orphaned = append(orphaned, i.ID)
		}
	}
	sort.Strings(orphaned)
	for _, id := range orphaned {
		sy, _ := byID[id].GetSync()
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s: mirrored issue #%d is gone from %s — deleted or transferred; skipped", id, sy.Number, repo))
		plan.Actions = append(plan.Actions, PullAction{IssueID: id, Kind: PullSkip, Reason: "remote deleted or transferred"})
	}

	for _, a := range plan.Actions {
		plan.Conflicts = append(plan.Conflicts, a.Conflicts...)
	}
	return plan, nil
}

// matchLocal resolves the local issue for one remote: the mirror-owned
// bookmark first (the only trustworthy number), then the embedded body
// marker, then an external_ref that parses into the target repo.
func matchLocal(r *RemoteIssue, byID map[string]*store.Issue, byBook map[int]*store.Issue, byRef map[string]*store.Issue, repoLower string) *store.Issue {
	if loc, ok := byBook[r.Number]; ok {
		return loc
	}
	for _, mid := range markersIn(r.Body) {
		if loc, ok := byID[mid]; ok {
			return loc
		}
	}
	if loc, ok := byRef[repoLower+"#"+strconv.Itoa(r.Number)]; ok {
		return loc
	}
	return nil
}

// planMerge computes the 3-way merge for one matched pair and the comments to
// adopt. Never writes.
func planMerge(ctx context.Context, ix *store.Index, rem Remote, repo string, local *store.Issue, r *RemoteIssue, warns *[]string) PullAction {
	a := PullAction{IssueID: local.ID, RemoteNumber: r.Number, RemoteURL: r.URL}

	sy, hasSync := local.GetSync()
	base := sy.Base
	hasBase := len(base) > 0
	hashFresh := hasSync && sy.Hash != "" && sy.Hash == payloadHash(composePayload(local, ix))

	merged := *local // shallow copy; slices replaced below before any mutation
	merged.Labels = append([]string(nil), local.Labels...)

	var conflicts []FieldConflict
	pending := false
	changed := false

	// Body decomposition feeds description/design/acceptance (+ close reason
	// for a remote-driven close).
	desc, design, accept, closeReason := decomposeBody(r.Body, local.ID)

	// --- string fields: title, description, design, acceptance_criteria ---
	setStr := func(dst *string, v string) { *dst = v }
	mergeString("title", local.Title, r.Title, base, hasBase, hashFresh,
		func(v string) { setStr(&merged.Title, v) }, &conflicts, &pending, &changed)
	mergeString("description", strings.TrimSpace(local.Description), desc, base, hasBase, hashFresh,
		func(v string) { setStr(&merged.Description, v) }, &conflicts, &pending, &changed)
	mergeString("design", strings.TrimSpace(local.Design), design, base, hasBase, hashFresh,
		func(v string) { setStr(&merged.Design, v) }, &conflicts, &pending, &changed)
	mergeString("acceptance_criteria", strings.TrimSpace(local.Acceptance), accept, base, hasBase, hashFresh,
		func(v string) { setStr(&merged.Acceptance, v) }, &conflicts, &pending, &changed)

	// --- assignee (multi → first, lossy) ---
	remoteAssignee := ""
	if len(r.Assignees) > 0 {
		remoteAssignee = strings.TrimSpace(r.Assignees[0])
	}
	mergeString("assignee", strings.TrimSpace(local.Assignee), remoteAssignee, base, hasBase, hashFresh,
		func(v string) { setStr(&merged.Assignee, v) }, &conflicts, &pending, &changed)

	// --- labels: remote set minus the push vocabulary (type:/priority:) ---
	mergeLabels(local, stripVocab(r.Labels), base, hasBase, hashFresh, &merged, &conflicts, &pending, &changed)

	// --- status: compared in PUSHED space (in_progress ≡ open, lossy) ---
	mergeStatus(local, r, base, hasBase, hashFresh, &merged, closeReason, &conflicts, &pending, &changed)

	// --- comments: create-missing reverse ---
	pulled := map[string]string{}
	if hasSync {
		pulled = sy.Pulled
	}
	localComments := map[string]bool{}
	for _, c := range local.Comments {
		localComments[c.ID] = true
	}
	var newComments []PullComment
	if r.CommentCount > 0 {
		rcs, err := rem.ListComments(ctx, repo, r.Number)
		if err != nil {
			// Comments are deferred with a warning; the field merge still stands.
			*warns = append(*warns, fmt.Sprintf("%s: could not fetch comments for #%d: %v — comment pull deferred", local.ID, r.Number, err))
		} else {
			for _, rc := range rcs {
				if rc.ID != "" {
					if _, ok := pulled[rc.ID]; ok {
						continue // already adopted
					}
				}
				if len(markersIn(rc.Body)) > 0 {
					continue // bleat-originated (D2): never re-adopted
				}
				c := store.Comment{
					ID:        store.NewUUID(),
					Author:    rc.Author,
					Text:      stripTrailingMarker(rc.Body),
					CreatedAt: remoteT(rc.CreatedAt),
				}
				newComments = append(newComments, PullComment{RemoteID: rc.ID, Comment: c})
			}
		}
	}
	a.Comments = newComments

	// --- decision ---
	for i := range conflicts {
		conflicts[i].ID = local.ID
	}
	switch {
	case len(conflicts) > 0:
		a.Kind = PullUpdate
		a.Reason = fmt.Sprintf("conflict: %d field(s) changed on both sides", len(conflicts))
		a.Conflicts = conflicts
		a.Merged = nil // nothing will be written for this issue
	case len(newComments) > 0 || changed:
		a.Kind = PullUpdate
		a.Reason = "remote changed"
		merged.Comments = appendCommentCopies(local.Comments, newComments)
		a.Merged = &merged
		a.Advance = !pending // no pending local edit → the mirror already holds the merged content
	default:
		a.Kind = PullSkip
		if pending {
			a.Reason = "local edits pending push"
		} else {
			a.Reason = "unchanged"
		}
	}
	return a
}

// mergeString runs the 3-way merge for one string field. Comparison is on the
// raw passed values (callers pre-trim); the winner is set via apply.
func mergeString(name, localV, remoteV string, base map[string]any, hasBase, hashFresh bool, apply func(string), conflicts *[]FieldConflict, pending, changed *bool) {
	if localV == remoteV {
		return // both same → keep local
	}
	if !hasBase {
		if hashFresh {
			// Local provably unchanged since the last push → the remote
			// change wins cleanly even without a snapshot.
			apply(remoteV)
			*changed = true
			return
		}
		*conflicts = append(*conflicts, FieldConflict{Field: name, Local: localV, Remote: remoteV, Base: nil})
		return
	}
	baseV := metaString(base[name])
	switch {
	case baseV == localV:
		apply(remoteV) // only remote changed → take it
		*changed = true
	case baseV == remoteV:
		*pending = true // only local changed → keep local; a push must still mirror it
	default:
		*conflicts = append(*conflicts, FieldConflict{Field: name, Local: localV, Remote: remoteV, Base: baseV})
	}
}

// mergeLabels runs the 3-way merge on normalized label SETS (order-free).
func mergeLabels(local *store.Issue, remoteLabels []string, base map[string]any, hasBase, hashFresh bool, merged *store.Issue, conflicts *[]FieldConflict, pending, changed *bool) {
	localSet := sortedLabels(store.NormalizeLabels(local.Labels))
	remoteSet := sortedLabels(store.NormalizeLabels(remoteLabels))
	if labelsEqual(localSet, remoteSet) {
		return
	}
	if !hasBase {
		if hashFresh {
			merged.Labels = append([]string(nil), remoteSet...)
			*changed = true
			return
		}
		*conflicts = append(*conflicts, FieldConflict{Field: "labels", Local: localSet, Remote: remoteSet, Base: nil})
		return
	}
	baseSet := sortedLabels(store.NormalizeLabels(metaStrings(base["labels"])))
	switch {
	case labelsEqual(baseSet, localSet):
		merged.Labels = append([]string(nil), remoteSet...)
		*changed = true
	case labelsEqual(baseSet, remoteSet):
		*pending = true
	default:
		*conflicts = append(*conflicts, FieldConflict{Field: "labels", Local: localSet, Remote: remoteSet, Base: baseSet})
	}
}

// mergeStatus runs the 3-way merge on the open/closed state, compared in
// PUSHED space so the local-only in_progress refinement never reads as a
// change (in_progress ≡ open, lossy by design). Taking the remote side
// closes or reopens the merged issue with remote facts.
func mergeStatus(local *store.Issue, r *RemoteIssue, base map[string]any, hasBase, hashFresh bool, merged *store.Issue, closeReason string, conflicts *[]FieldConflict, pending, changed *bool) {
	localPushed := pushedStatus(local.Status)
	if localPushed == r.State {
		return
	}
	if !hasBase {
		if hashFresh {
			applyRemoteState(merged, r, closeReason)
			*changed = true
			return
		}
		*conflicts = append(*conflicts, FieldConflict{Field: "status", Local: local.Status, Remote: r.State, Base: nil})
		return
	}
	basePushed := pushedStatus(metaString(base["status"]))
	switch {
	case basePushed == localPushed:
		applyRemoteState(merged, r, closeReason)
		*changed = true
	case basePushed == r.State:
		*pending = true // local closed/reopened since the last push
	default:
		*conflicts = append(*conflicts, FieldConflict{Field: "status", Local: local.Status, Remote: r.State, Base: metaString(base["status"])})
	}
}

// applyRemoteState closes or reopens merged per the remote's state.
func applyRemoteState(merged *store.Issue, r *RemoteIssue, closeReason string) {
	if r.State == "closed" {
		merged.Status = store.StatusClosed
		merged.CloseReason = closeReason
		if merged.CloseReason == "" {
			merged.CloseReason = "closed on GitHub"
		}
		if t := remoteT(r.ClosedAt); !t.IsZero() {
			merged.ClosedAt = t
		}
		return
	}
	merged.Status = store.StatusOpen
	merged.ClosedAt = store.T{}
	merged.CloseReason = ""
}

// planAdopt builds the create action for a remote-only issue: a fresh bleat
// issue mirroring the remote (id minted unreserved, write-free), its comments
// adopted, and the bookmark the apply must record. hash stays EMPTY (the
// issue has never been pushed); base IS set — the remote's current state is
// the sync point for future merges.
func planAdopt(ctx context.Context, st *store.Store, rem Remote, repo, prefix string, r *RemoteIssue, warns *[]string) (*PullAction, error) {
	id := st.SuggestID(prefix)
	desc, design, accept, closeReason := decomposeBody(r.Body, "")

	iss := &store.Issue{
		ID:       id,
		Title:    r.Title,
		Priority: 2,
		Status:   store.StatusOpen,
	}
	iss.IssueType = "task"
	iss.Description = desc
	iss.Design = design
	iss.Acceptance = accept
	iss.ExternalRef = r.URL
	if len(r.Assignees) > 0 {
		iss.Assignee = strings.TrimSpace(r.Assignees[0])
	}
	iss.Labels = sortedLabels(store.NormalizeLabels(stripVocab(r.Labels)))
	iss.CreatedAt = remoteT(r.CreatedAt)
	if iss.CreatedAt.IsZero() {
		iss.CreatedAt = store.NewT(time.Now().UTC())
	}
	iss.CreatedBy = r.Author
	if iss.CreatedBy == "" {
		iss.CreatedBy = "remote"
	}
	if r.State == "closed" {
		iss.Status = store.StatusClosed
		iss.CloseReason = closeReason
		if iss.CloseReason == "" {
			iss.CloseReason = "closed on GitHub"
		}
		if t := remoteT(r.ClosedAt); !t.IsZero() {
			iss.ClosedAt = t
		}
	}

	// Adopt every comment (there are no local twins to dedup against);
	// strip markers of dead local ids and record the backend ids.
	var comments []PullComment
	if r.CommentCount > 0 {
		rcs, err := rem.ListComments(ctx, repo, r.Number)
		if err == nil {
			for _, rc := range rcs {
				c := store.Comment{
					ID:        store.NewUUID(),
					Author:    rc.Author,
					Text:      stripTrailingMarker(rc.Body),
					CreatedAt: remoteT(rc.CreatedAt),
				}
				comments = append(comments, PullComment{RemoteID: rc.ID, Comment: c})
			}
			iss.Comments = appendCommentCopies(nil, comments)
		} else {
			// A fetch failure defers comment adoption; the issue itself is
			// still adopted (the next pull adopts the comments).
			*warns = append(*warns, fmt.Sprintf("#%d: could not fetch comments: %v — comment pull deferred", r.Number, err))
		}
	}

	return &PullAction{
		IssueID:      id,
		Kind:         PullCreate,
		Reason:       "no matching bleat issue",
		RemoteNumber: r.Number,
		RemoteURL:    r.URL,
		Merged:       iss,
		Comments:     comments,
		Advance:      true, // base advances to the adopted state; hash stays empty
	}, nil
}

// --- body decomposition -----------------------------------------------------

// bodySection headers as composeBody emits them.
var bodyHeaders = []struct {
	name   string
	header string
}{
	{"design", "## Design\n\n"},
	{"acceptance_criteria", "## Acceptance Criteria\n\n"},
	{"close_reason", "## Close Reason\n\n"},
}

// decomposeBody parses a remote body back into bleat's content fields,
// mirroring composeBody's stable order: description, then the recognized
// "## …" sections, then blocked lines, then the marker (LAST). The parse is
// best-effort and deterministic: the marker footer and any trailing
// all-"Blocked by …"-line paragraphs are stripped, recognized section headers
// split the body, and everything unrecognized stays in the section it sits
// in (leading text = description). Human edits that keep the canonical shape
// round-trip exactly; free-form edits degrade gracefully (content preserved).
func decomposeBody(body, markerID string) (desc, design, acceptance, closeReason string) {
	b := body
	if markerID != "" {
		mk := marker(markerID)
		if b == mk {
			b = ""
		} else if strings.HasSuffix(b, "\n\n"+mk) {
			b = strings.TrimSuffix(b, "\n\n"+mk)
		}
	} else if m := markerRE.FindString(b); m != "" {
		// Adoption: the remote may carry a dead twin's marker footer.
		// Strip only an exact trailing marker; an embedded marker is
		// content.
		if b == m {
			b = ""
		} else if strings.HasSuffix(b, "\n\n"+m) {
			b = strings.TrimSuffix(b, "\n\n"+m)
		}
	}
	b = stripBlockedTail(b)

	type section struct {
		start, contentStart, end int
		name                     string
	}
	var secs []section
	rest := b
	offset := 0
	for {
		var found struct {
			name    string
			at, rel int
		}
		for _, h := range bodyHeaders {
			rel := findHeaderAtParagraph(rest, h.header)
			if rel >= 0 && (found.name == "" || rel < found.rel) {
				found = struct {
					name    string
					at, rel int
				}{h.name, offset + rel, rel}
			}
		}
		if found.name == "" {
			break
		}
		hdr := headerFor(found.name)
		secs = append(secs, section{start: found.at, contentStart: found.at + len(hdr), name: found.name})
		if len(secs) > 1 {
			secs[len(secs)-2].end = found.at
		}
		rest = rest[found.rel+len(hdr):]
		offset += found.rel + len(hdr)
	}
	if len(secs) > 0 {
		secs[len(secs)-1].end = len(b)
		desc = strings.TrimSpace(b[:secs[0].start])
	} else {
		desc = strings.TrimSpace(b)
	}
	for _, sc := range secs {
		v := strings.TrimSpace(b[sc.contentStart:sc.end])
		switch sc.name {
		case "design":
			design = v
		case "acceptance_criteria":
			acceptance = v
		case "close_reason":
			closeReason = v
		}
	}
	return desc, design, acceptance, closeReason
}

// headerFor maps a section name back to its header string.
func headerFor(name string) string {
	for _, h := range bodyHeaders {
		if h.name == name {
			return h.header
		}
	}
	return ""
}

// findHeaderAtParagraph returns the offset where header occurs at a paragraph
// start (position 0 or after "\n\n"), or -1.
func findHeaderAtParagraph(s, header string) int {
	from := 0
	for {
		i := strings.Index(s[from:], header)
		if i < 0 {
			return -1
		}
		at := from + i
		if at == 0 || (at >= 2 && s[at-2:at] == "\n\n") {
			return at
		}
		from = at + 1
	}
}

// blockedLineRE matches composeBody's blocked-by emission:
// "Blocked by #N" or "Blocked by <bleat-id>".
var blockedLineRE = regexp.MustCompile(`^Blocked by (?:#\d+|\S+)$`)

// stripBlockedTail removes trailing paragraphs whose EVERY line is a
// "Blocked by …" line — composeBody's dependency mirror — so the parsed
// description compares cleanly against the base description.
func stripBlockedTail(b string) string {
	for {
		i := strings.LastIndex(b, "\n\n")
		var para string
		if i < 0 {
			para = b
		} else {
			para = b[i+2:]
		}
		allBlocked := para != ""
		for _, line := range strings.Split(para, "\n") {
			if !blockedLineRE.MatchString(line) {
				allBlocked = false
				break
			}
		}
		if !allBlocked {
			return b
		}
		if i < 0 {
			return ""
		}
		b = b[:i]
	}
}

// --- small helpers ----------------------------------------------------------

// stripVocab removes the push-added vocabulary labels (type:*/priority:*).
func stripVocab(labels []string) []string {
	var out []string
	for _, l := range labels {
		if strings.HasPrefix(l, "type:") || strings.HasPrefix(l, "priority:") {
			continue
		}
		out = append(out, l)
	}
	return out
}

// pushedStatus maps a bleat status into the pushed open/closed space.
func pushedStatus(status string) string {
	if status == store.StatusClosed {
		return "closed"
	}
	return "open"
}

// remoteT parses a remote RFC3339 timestamp into a store T; zero when absent
// or unparsable.
func remoteT(s string) store.T {
	if s == "" {
		return store.T{}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return store.NewT(t)
	}
	return store.T{}
}

// stripTrailingMarker removes a trailing bleat marker footer from a comment
// body (protocol noise, not content).
func stripTrailingMarker(body string) string {
	var ids []string
	// reuse markersIn via the shared regexp on the last marker only
	for _, m := range markerRE.FindAllStringSubmatchIndex(body, -1) {
		ids = append(ids, body[m[0]:m[1]])
		_ = m
	}
	if len(ids) == 0 {
		return body
	}
	tail := ids[len(ids)-1]
	if strings.HasSuffix(body, tail) {
		out := strings.TrimSuffix(body, tail)
		return strings.TrimSuffix(out, "\n\n")
	}
	return body
}

// metaString coerces a base-snapshot value to a string.
func metaString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// metaStrings coerces a base-snapshot value to a string slice.
func metaStrings(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, e := range t {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// sortedLabels returns a deterministic (sorted) copy.
func sortedLabels(ls []string) []string {
	out := append([]string(nil), ls...)
	sort.Strings(out)
	return out
}

// labelsEqual compares two label sets.
func labelsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// appendCommentCopies builds the merged comment list: existing comments (in
// order) plus the newly adopted ones (in remote order).
func appendCommentCopies(existing []store.Comment, adopted []PullComment) []store.Comment {
	out := append([]store.Comment(nil), existing...)
	for _, pc := range adopted {
		out = append(out, pc.Comment)
	}
	return out
}
