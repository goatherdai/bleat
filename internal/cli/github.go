package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/goatherdai/bleat/internal/remotesync"
)

// The GitHub sync ENGINE (planning, apply, identity matching, the REST
// adapter) lives in internal/remotesync — the facade-first sync package the
// CLI, MCP and embedded consumers share (M7/1, docs/DESIGN.md). This file is
// the presentation layer only: flags, repo resolution, envelope rendering
// and the post-apply commit.

// githubAPIBase returns the REST base URL to use: BLEAT_GITHUB_API_BASE when
// set (a test seam for pointing the client at an httptest server), else the
// public api.github.com.
func githubAPIBase() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("BLEAT_GITHUB_API_BASE")), "/"); v != "" {
		return v
	}
	return remotesync.DefaultGitHubAPIBase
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

	ctx := context.Background()
	rem := remotesync.NewGitHubRemote(token, githubAPIBase())
	plan, err := remotesync.PlanPush(ctx, e.Store, rem, repo)
	if err != nil {
		return e.fail(err)
	}
	plan.RepoSource = source

	if f.truthy("dry-run") {
		if e.json {
			e.printJSON(renderDryRunJSON(plan))
		} else {
			e.renderDryRunHuman(plan)
		}
		return 0
	}

	// Bookmarks are written to the store (nested mode: the issues repo, so
	// the code checkout stays clean), then committed there — the same
	// one-commit-per-mutation rule as every other write verb. Outside a git
	// repo the commit is a no-op.
	rep, err := remotesync.ApplyPush(ctx, e.Store, rem, plan)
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
// returned source string is surfaced in the report so the caller knows where
// the repo came from.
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

// --- rendering -------------------------------------------------------------

// renderDryRunJSON renders the dry-run census. Keys are alphabetical (the
// repo's envelope rule via map marshaling), and nothing here writes anywhere.
func renderDryRunJSON(plan *remotesync.PushPlan) string {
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
func renderApplyJSON(rep *remotesync.PushReport) string {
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

func actionJSON(a remotesync.PushAction) map[string]any {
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

func resultJSON(r remotesync.PushResult) map[string]any {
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

func planCounts(plan *remotesync.PushPlan) (create, update, skip, comments int) {
	for _, a := range plan.Actions {
		switch a.Kind {
		case remotesync.ActionCreate:
			create++
		case remotesync.ActionUpdate:
			update++
		case remotesync.ActionSkip:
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
func (e *Env) renderDryRunHuman(plan *remotesync.PushPlan) {
	create, update, skip, comments := planCounts(plan)
	e.printf("github push --dry-run → %s (source: %s): would create %d, update %d, skip %d, comment %d\n",
		plan.Repo, plan.RepoSource, create, update, skip, comments)
	for _, w := range plan.Warnings {
		fmt.Fprintf(e.Stderr, "warning: %s\n", w)
	}
}

// renderApplyHuman writes the apply RESULT summary to stdout (warnings stderr).
func (e *Env) renderApplyHuman(rep *remotesync.PushReport) {
	e.printf("github push → %s (source: %s): created %d, updated %d, skipped %d, comments %d\n",
		rep.Repo, rep.RepoSource, rep.Created, rep.Updated, rep.Skipped, rep.CommentsCreated)
	for _, w := range rep.Warnings {
		fmt.Fprintf(e.Stderr, "warning: %s\n", w)
	}
}
