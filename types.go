package bleat

import (
	"time"

	"github.com/goatherdai/bleat/internal/git"
	"github.com/goatherdai/bleat/internal/store"
)

// The data types are ALIASES of the internal store types, never copies. An
// alias preserves the single-schema contract: an Issue read through the facade
// is the exact same type the command-line tools read and write, so values pass
// freely between the facade, the CLI and any future embedding consumer (for
// example an MCP server), and there is one definition to keep honest. Because
// these are aliases, every exported method on the underlying type (Index.Ready,
// Filter.Matches, Issue.AddDependency, …) is available to facade consumers
// without re-forwarding.
type (
	Issue      = store.Issue
	Dependency = store.Dependency
	Comment    = store.Comment
	Meta       = store.Meta
	T          = store.T
	// Index must come from NewIndex or Store.Index: those constructors
	// precompute the derivation maps. A hand-built Index{Issues: ...} has nil
	// maps and silently wrong ready/blocked derivation.
	Index        = store.Index
	Filter       = store.Filter
	Stats        = store.Stats
	Config       = store.Config
	Check        = store.Check
	DoctorReport = store.DoctorReport
	Memory       = store.Memory
	ImportResult = store.ImportResult
	ImportPlan   = store.ImportPlan
	ImportCensus = store.ImportCensus
	SyncState    = store.SyncState
	SyncResult   = git.SyncResult
	DepResult    = store.DepResult
)

// Issue statuses. "blocked" is derived at read time and never stored.
const (
	StatusOpen       = store.StatusOpen
	StatusInProgress = store.StatusInProgress
	StatusClosed     = store.StatusClosed
)

// Dependency types. An edge is stored once, on the dependent issue.
const (
	DepBlocks         = store.DepBlocks
	DepRelated        = store.DepRelated
	DepParent         = store.DepParent
	DepDiscoveredFrom = store.DepDiscoveredFrom
	DepDuplicates     = store.DepDuplicates
)

// DepTypes is the closed vocabulary of canonical dependency edge types.
var DepTypes = store.DepTypes

// Doctor check statuses. A warn never fails; a fail does.
const (
	CheckOK   = store.CheckOK
	CheckWarn = store.CheckWarn
	CheckFail = store.CheckFail
)

// On-disk layout names.
const (
	DirName         = store.DirName
	ConfigName      = store.ConfigName
	MemoriesDirName = store.MemoriesDirName
	GitignoreName   = store.GitignoreName
	PointerName     = store.PointerName
)

// Errors are the SAME values the store returns, so errors.Is works across the
// facade boundary without a second identity for callers to reconcile.
var (
	ErrNotInitialized = store.ErrNotInitialized
	ErrNotFound       = store.ErrNotFound
	ErrMemoryNotFound = store.ErrMemoryNotFound
)

// NotInitializedHint is the ONE home of the init-hint text: the CLI's
// not-initialized stderr (Error: + Hint: lines) and the MCP server's merged
// tool-error sentence both render it, so the wording cannot drift.
const NotInitializedHint = "run 'bleat init' to create .issues/, or set BLEAT_DIR to point at it"

// NewT stamps tm in UTC as a store timestamp.
func NewT(tm time.Time) T { return store.NewT(tm) }

// NewUUID returns a random RFC 4122 version-4 UUID (used for comment ids).
func NewUUID() string { return store.NewUUID() }

// Slugify folds text into a memory-key slug.
func Slugify(text string) string { return store.Slugify(text) }

// NormalizeDepType folds a dependency-type spelling onto the canonical vocabulary.
func NormalizeDepType(t string) string { return store.NormalizeDepType(t) }

// ValidDepType reports whether t normalizes to a documented dependency type.
func ValidDepType(t string) bool { return store.ValidDepType(t) }

// ValidateDepType checks a dep type against the closed vocabulary and returns
// its canonical spelling; empty defaults to blocks.
func ValidateDepType(t string) (string, error) { return store.ValidateDepType(t) }

// DepEdgeType returns the canonical type of the existing edge to dependsOn.
func DepEdgeType(i *Issue, dependsOn string) string { return store.DepEdgeType(i, dependsOn) }

// DepTypesToRemove returns the sorted, unique canonical types of edges to
// dependsOn that RemoveDependency would drop.
func DepTypesToRemove(i *Issue, dependsOn, typ string) []string {
	return store.DepTypesToRemove(i, dependsOn, typ)
}

// NormalizeLabels trims, de-duplicates and drops state-duplicating labels.
func NormalizeLabels(labels []string) []string { return store.NormalizeLabels(labels) }
