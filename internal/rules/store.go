package rules

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// ErrNotFound is returned for a rule ID that does not exist.
var ErrNotFound = errors.New("rule not found")

// Scope says which tier, and which parent folder and project within it, a
// stored rule belongs to.
type Scope struct {
	Tier Tier
	// FolderID is the shared parent folder ID; set for the parent and
	// project tiers.
	FolderID string
	// Project is the project name; set for the project tier.
	Project string
}

// Global is the scope of global rules.
func Global() Scope { return Scope{Tier: TierGlobal} }

// ParentFolder is the scope of rules for one parent folder.
func ParentFolder(folderID string) Scope {
	return Scope{Tier: TierParent, FolderID: folderID}
}

// ProjectScope is the scope of rules for one project.
func ProjectScope(folderID, project string) Scope {
	return Scope{Tier: TierProject, FolderID: folderID, Project: project}
}

func (s Scope) validate() error {
	switch s.Tier {
	case TierGlobal:
		if s.FolderID != "" || s.Project != "" {
			return errors.New("a global rule has no folder or project")
		}
	case TierParent:
		if s.FolderID == "" || s.Project != "" {
			return errors.New("a parent folder rule needs a folder and no project")
		}
	case TierProject:
		if s.FolderID == "" || s.Project == "" {
			return errors.New("a project rule needs a folder and a project")
		}
	default:
		return fmt.Errorf("unknown rule tier %q", s.Tier)
	}

	return nil
}

// StoredRule is a rule as kept in the database.
type StoredRule struct {
	Rule

	Scope    Scope
	Position int64
	Created  time.Time
}

// Store keeps the three database tiers of rules.
type Store struct {
	db *sql.DB
}

// NewStore returns a rule store on the state database.
func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

// Add appends a rule to the end of its scope, where it takes precedence
// over the rules already there.
func (s *Store) Add(
	ctx context.Context, kind Kind, scope Scope, pattern string,
) (StoredRule, error) {
	if !kind.Valid() {
		return StoredRule{}, fmt.Errorf("unknown rule kind %q", kind)
	}

	err := scope.validate()
	if err != nil {
		return StoredRule{}, err
	}

	p, err := ParsePattern(pattern)
	if err != nil {
		return StoredRule{}, err
	}

	id, err := newID()
	if err != nil {
		return StoredRule{}, err
	}

	now := time.Now().UTC()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return StoredRule{}, fmt.Errorf("begin: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	var pos int64

	err = tx.QueryRowContext(ctx, `
SELECT coalesce(max(position), 0) + 1 FROM rule
WHERE kind = ? AND tier = ? AND folder_id IS ? AND project IS ?`,
		kind, scope.Tier, nullable(scope.FolderID), nullable(scope.Project),
	).Scan(&pos)
	if err != nil {
		return StoredRule{}, fmt.Errorf("find rule position: %w", err)
	}

	_, err = tx.ExecContext(ctx, `
INSERT INTO rule(id, kind, tier, folder_id, project, position, pattern, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, kind, scope.Tier, nullable(scope.FolderID), nullable(scope.Project),
		pos, pattern, now.Format(time.RFC3339Nano))
	if err != nil {
		return StoredRule{}, fmt.Errorf("insert rule: %w", err)
	}

	err = tx.Commit()
	if err != nil {
		return StoredRule{}, fmt.Errorf("commit: %w", err)
	}

	return StoredRule{
		Rule: Rule{
			ID: id, Kind: kind, Tier: scope.Tier, Pattern: p,
		},
		Scope:    scope,
		Position: pos,
		Created:  now,
	}, nil
}

// Delete removes a rule.
func (s *Store) Delete(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM rule WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete rule: %w", err)
	}

	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete rule: %w", err)
	}

	if n == 0 {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}

	return nil
}

// List returns the rules of one kind in one scope, in evaluation order.
func (s *Store) List(ctx context.Context, kind Kind, scope Scope) ([]StoredRule, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, tier, folder_id, project, position, pattern, created_at FROM rule
WHERE kind = ? AND tier = ? AND folder_id IS ? AND project IS ?
ORDER BY position, id`,
		kind, scope.Tier, nullable(scope.FolderID), nullable(scope.Project))
	if err != nil {
		return nil, fmt.Errorf("list rules: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var out []StoredRule

	for rows.Next() {
		var (
			r                StoredRule
			folder, project  sql.NullString
			pattern, created string
		)

		err := rows.Scan(&r.ID, &r.Tier, &folder, &project, &r.Position,
			&pattern, &created)
		if err != nil {
			return nil, fmt.Errorf("read rule: %w", err)
		}

		r.Kind = kind
		r.Scope = Scope{Tier: r.Tier, FolderID: folder.String, Project: project.String}
		r.Created, _ = time.Parse(time.RFC3339Nano, created)

		r.Pattern, err = ParsePattern(pattern)
		if err != nil {
			// A stored rule this binary cannot parse, written by a
			// newer peer perhaps, is skipped rather than failing
			// every scan.
			continue
		}

		out = append(out, r)
	}

	err = rows.Err()
	if err != nil {
		return nil, fmt.Errorf("list rules: %w", err)
	}

	return out, nil
}

// Matcher loads every layer of one kind that applies to a project: the
// defaults, then the global, parent folder and project tiers.
func (s *Store) Matcher(
	ctx context.Context, kind Kind, folderID, project string,
) (*Matcher, error) {
	all := Defaults(kind)

	for _, scope := range []Scope{
		Global(), ParentFolder(folderID), ProjectScope(folderID, project),
	} {
		stored, err := s.List(ctx, kind, scope)
		if err != nil {
			return nil, err
		}

		for _, r := range stored {
			all = append(all, r.Rule)
		}
	}

	return NewMatcher(all), nil
}

// Engine loads the ignore and demotion matchers for a project.
func (s *Store) Engine(ctx context.Context, folderID, project string) (*Engine, error) {
	ign, err := s.Matcher(ctx, Ignore, folderID, project)
	if err != nil {
		return nil, err
	}

	dem, err := s.Matcher(ctx, Demote, folderID, project)
	if err != nil {
		return nil, err
	}

	return &Engine{Ignore: ign, Demote: dem}, nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}

	return s
}

func newID() (string, error) {
	var b [16]byte

	_, err := rand.Read(b[:])
	if err != nil {
		return "", fmt.Errorf("generate rule ID: %w", err)
	}

	return hex.EncodeToString(b[:]), nil
}
