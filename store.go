package bleat

import (
	"errors"
	"io"
	"strings"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// Config reads .issues/config.json, defaulting the prefix when the file is
// absent.
func (s *Store) Config() (Config, error) { return s.s.Config() }

// Path is the file that holds id.
func (s *Store) Path(id string) string { return s.s.Path(id) }

// Exists reports whether id already has a file.
func (s *Store) Exists(id string) bool { return s.s.Exists(id) }

// Load reads one issue; a missing issue wraps ErrNotFound.
func (s *Store) Load(id string) (*Issue, error) { return s.s.Load(id) }

// Save writes one issue atomically (temp file + fsync + rename + dir fsync).
func (s *Store) Save(i *Issue) error { return s.s.Save(i) }

// LoadAll reads every issue file, sorted by id.
func (s *Store) LoadAll() ([]*Issue, error) { return s.s.LoadAll() }

// NewID allocates a fresh <prefix>-<suffix> id and reserves it on disk so two
// concurrent creates cannot collide.
func (s *Store) NewID(prefix string) (string, error) { return s.s.NewID(prefix) }

// Claim marks the issue in_progress in one atomic write. The assignee is set
// only when currently empty: claiming an already-assigned issue keeps the
// prior assignee (started_at is refreshed either way).
func (s *Store) Claim(i *Issue, actor string, now time.Time) error {
	return s.s.Claim(i, actor, now)
}

// CloseIssue closes the issue in one atomic write; an empty reason defaults to
// "Closed".
func (s *Store) CloseIssue(i *Issue, reason string, now time.Time) error {
	return s.s.CloseIssue(i, reason, now)
}

// Reopen returns the issue to the open state in one atomic write.
func (s *Store) Reopen(i *Issue, now time.Time) error { return s.s.Reopen(i, now) }

// AddComment appends a comment to i and persists it, generating the id and
// timestamp — the composition `bleat comment` performs, without importing the
// CLI. Text is whitespace-trimmed and empty or whitespace-only text is
// rejected before any write, mirroring the CLI's text policy.
func (s *Store) AddComment(i *Issue, author, text string, now time.Time) (Comment, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Comment{}, errors.New("comment needs text")
	}
	c := store.Comment{ID: store.NewUUID(), Author: author, Text: text, CreatedAt: store.NewT(now)}
	cp := copyForAppend(i)
	cp.Comments = append(cp.Comments, c)
	cp.UpdatedAt = store.NewT(now)
	if err := s.s.Save(&cp); err != nil {
		return Comment{}, err
	}
	*i = cp
	return c, nil
}

// AddNote appends a note line to i's notes and persists it — the composition
// `bleat note` performs. Text is whitespace-trimmed and empty or
// whitespace-only text is rejected before any write, mirroring the CLI's text
// policy.
func (s *Store) AddNote(i *Issue, text string, now time.Time) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("note needs text")
	}
	cp := copyForAppend(i)
	if cp.Notes == "" {
		cp.Notes = text
	} else {
		cp.Notes += "\n" + text
	}
	cp.UpdatedAt = store.NewT(now)
	if err := s.s.Save(&cp); err != nil {
		return err
	}
	*i = cp
	return nil
}

// copyForAppend shallow-copies i for a compose-then-Save append, giving the
// slices Save may touch their own backing arrays: the appended Comments slice
// must not share storage with the caller's, and Save→Normalize folds
// Dependencies in place. A failed Save therefore leaves the caller's Issue
// completely untouched; on success the caller adopts the saved (normalized)
// copy wholesale.
func copyForAppend(i *Issue) Issue {
	cp := *i
	cp.Comments = append([]store.Comment(nil), i.Comments...)
	cp.Dependencies = append([]store.Dependency(nil), i.Dependencies...)
	return cp
}

// ImportJSONL reads a bd JSONL export and writes one file per issue, keeping
// ids verbatim.
func (s *Store) ImportJSONL(r io.Reader) (ImportResult, error) { return s.s.ImportJSONL(r) }

// PlanJSONL reports what an import would do, writing nothing.
func (s *Store) PlanJSONL(r io.Reader) (ImportPlan, error) { return s.s.PlanJSONL(r) }

// ImportFile imports a JSONL file ("-" means stdin).
func (s *Store) ImportFile(path string, stdin io.Reader) (ImportResult, error) {
	return s.s.ImportFile(path, stdin)
}

// PlanFile is the dry-run counterpart of ImportFile ("-" means stdin).
func (s *Store) PlanFile(path string, stdin io.Reader) (ImportPlan, error) {
	return s.s.PlanFile(path, stdin)
}

// ExportJSONL writes every issue as one JSON line, sorted by id.
func (s *Store) ExportJSONL(w io.Writer) (int, error) { return s.s.ExportJSONL(w) }

// Doctor validates the database and returns its integrity report.
func (s *Store) Doctor() (*DoctorReport, error) { return s.s.Doctor() }
