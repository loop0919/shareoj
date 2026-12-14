// Package profiles persists user-chosen identities separately from Cognito subjects.
package profiles

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"judge/api/internal/database"
)

var (
	ErrNotFound    = errors.New("profile not found")
	ErrHandleTaken = errors.New("handle already used")
	ErrConflict    = errors.New("profile changed")
	// ErrDeleted marks an account removed by its owner; its tokens must not act as it.
	ErrDeleted = errors.New("account deleted")
	// ErrSuspended marks an account an operator suspended; its tokens must not act as it until the suspension is lifted.
	ErrSuspended = errors.New("account suspended")
)

// DeletedHandle matches the placeholder that replaces a deleted account's handle; nobody can choose it.
var DeletedHandle = regexp.MustCompile(`^deleted_[0-9a-f]{11}$`)

// Erase gives the owner's profile the anonymous shape a deleted account shows (ADR 0016), in the caller's transaction.
// Deletion and suspension both use it, so a suspended account shows exactly what a deleted one does.
// The placeholder fits the handle rule, so every query that joins profiles keeps working.
func Erase(ctx context.Context, tx pgx.Tx, owner string) error {
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE user_profiles SET handle=$2,avatar='',accounts='{}',deleted_at=clock_timestamp(),version=version+1 WHERE owner_id=$1`, owner, "deleted_"+hex.EncodeToString(suffix)[:11])
	return err
}

// HandleLock locks a handle until the transaction ends; $1 is 'handle:' and the handle. Whatever takes a handle or lets
// one go holds it, so that the handle a suspension keeps cannot be taken between a check and a write.
const HandleLock = `SELECT pg_advisory_xact_lock(hashtextextended($1, 709091003))`

type Accounts struct {
	X          string `json:"x"`
	AtCoder    string `json:"atcoder"`
	Codeforces string `json:"codeforces"`
	Yukicoder  string `json:"yukicoder"`
}

type Profile struct {
	Accounts  Accounts  `json:"accounts"`
	Handle    string    `json:"handle"`
	Avatar    string    `json:"avatar"`
	Version   int64     `json:"version"`
	CreatedAt time.Time `json:"createdAt"`
	// FolderView turns on the folder view beta of the owner's my page. SetFolderView saves it; Save keeps it.
	FolderView  bool `json:"folderView"`
	StatsPublic bool `json:"statsPublic"`
}
type Store struct{ pool *pgxpool.Pool }

func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// columns are what scan reads, in its order. Get reads two more columns after them.
const columns = `handle,avatar,version,created_at,accounts,folder_view,stats_public`

func scan(row pgx.Row) (Profile, error) {
	var p Profile
	err := row.Scan(&p.Handle, &p.Avatar, &p.Version, &p.CreatedAt, &p.Accounts, &p.FolderView, &p.StatsPublic)
	return p, err
}

// Get tells a suspension before a deletion, since a suspended profile is replaced as a deleted one is.
func (s *Store) Get(ctx context.Context, owner string) (Profile, error) {
	var p Profile
	var deleted, suspended bool
	err := s.pool.QueryRow(ctx, `SELECT `+columns+`,deleted_at IS NOT NULL,EXISTS(SELECT 1 FROM account_suspensions s WHERE s.owner_id=$1 AND s.lifted_at IS NULL) FROM user_profiles WHERE owner_id=$1`, owner).Scan(&p.Handle, &p.Avatar, &p.Version, &p.CreatedAt, &p.Accounts, &p.FolderView, &p.StatsPublic, &deleted, &suspended)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		err = ErrNotFound
	case err == nil && suspended:
		return Profile{}, ErrSuspended
	case err == nil && deleted:
		return Profile{}, ErrDeleted
	}
	return p, err
}

// Save registers the profile at version 0, or replaces the version the caller read. A handle a suspension keeps is
// taken. Changing the handle spends one of database.ConsumeHandleChange's changes; registering, keeping the handle,
// and a save that fails spend none, since the charge rolls back with the transaction.
func (s *Store) Save(ctx context.Context, owner, handle, avatar string, version int64, accounts Accounts) (Profile, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Profile{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	p, err := save(ctx, tx, owner, handle, avatar, version, accounts)
	var pgErr *pgconn.PgError
	switch {
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		if pgErr.ConstraintName == "user_profiles_handle_key" {
			return Profile{}, ErrHandleTaken
		}
		return Profile{}, ErrConflict
	case errors.Is(err, pgx.ErrNoRows):
		return Profile{}, ErrConflict
	case err != nil:
		return Profile{}, err
	}
	return p, tx.Commit(ctx)
}

func save(ctx context.Context, tx pgx.Tx, owner, handle, avatar string, version int64, accounts Accounts) (Profile, error) {
	if version == 0 {
		if err := claim(ctx, tx, handle); err != nil {
			return Profile{}, err
		}
		return scan(tx.QueryRow(ctx, `INSERT INTO user_profiles(owner_id,handle,avatar,accounts) VALUES ($1,$2,$3,$4) RETURNING `+columns, owner, handle, avatar, accounts))
	}
	// The row lock puts this save after a suspension of the account, which locks the row first too. A stale version or
	// a deleted account fails here, before the handle's lock and the charge.
	var current string
	if err := tx.QueryRow(ctx, `SELECT handle FROM user_profiles WHERE owner_id=$1 AND version=$2 AND deleted_at IS NULL FOR UPDATE`, owner, version).Scan(&current); err != nil {
		return Profile{}, err
	}
	if handle != current {
		if err := claim(ctx, tx, handle); err != nil {
			return Profile{}, err
		}
		if err := database.ConsumeHandleChange(ctx, tx, owner); err != nil {
			return Profile{}, err
		}
	}
	return scan(tx.QueryRow(ctx, `UPDATE user_profiles SET handle=$2,avatar=$3,accounts=$5,version=version+1 WHERE owner_id=$1 AND version=$4 AND deleted_at IS NULL RETURNING `+columns, owner, handle, avatar, version, accounts))
}

// claim takes the handle's lock and refuses a handle a suspension keeps. Under the lock, a suspension that keeps the
// handle has either committed, and is seen here, or not yet erased its profile, whose row then holds the handle.
func claim(ctx context.Context, tx pgx.Tx, handle string) error {
	if _, err := tx.Exec(ctx, HandleLock, "handle:"+handle); err != nil {
		return err
	}
	var kept bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM account_suspensions WHERE handle=$1 AND lifted_at IS NULL)`, handle).Scan(&kept); err != nil {
		return err
	}
	if kept {
		return ErrHandleTaken
	}
	return nil
}

// SetFolderView turns the folder view beta on or off. The version stays, since the switch is no edit of the profile:
// a settings page left open must still save after it. A deleted account keeps its value.
func (s *Store) SetFolderView(ctx context.Context, owner string, enabled bool) error {
	var deleted bool
	err := s.pool.QueryRow(ctx, `UPDATE user_profiles SET folder_view=CASE WHEN deleted_at IS NULL THEN $2 ELSE folder_view END WHERE owner_id=$1 RETURNING deleted_at IS NOT NULL`, owner, enabled).Scan(&deleted)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrNotFound
	case err == nil && deleted:
		return ErrDeleted
	}
	return err
}

// Icon is what a page shows beside a name.
type Icon struct {
	Handle string `json:"handle"`
	Avatar string `json:"avatar"`
}

// Icons reads the icons of many handles in one query, in handle order. Handles nobody has are left out, and so are
// deleted accounts.
func (s *Store) Icons(ctx context.Context, handles []string) ([]Icon, error) {
	rows, err := s.pool.Query(ctx, `SELECT handle,avatar FROM user_profiles WHERE handle=ANY($1) AND deleted_at IS NULL ORDER BY handle`, handles)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Icon])
}

// GetByHandle exposes only the chosen public identity.
func (s *Store) GetByHandle(ctx context.Context, handle string) (Profile, error) {
	p, err := scan(s.pool.QueryRow(ctx, `SELECT `+columns+` FROM user_profiles WHERE handle=$1 AND deleted_at IS NULL`, handle))
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return p, err
}
