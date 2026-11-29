// Package moderation suspends accounts for operators and lifts the suspensions. A suspended account looks deleted
// (ADR 0016) and its public work is taken down, but nothing is deleted, so lifting gives the account back.
package moderation

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"judge/api/internal/profiles"
)

type Store struct {
	Pool *pgxpool.Pool
	// Operators are the subjects of OPERATOR_SUBJECTS, who cannot be suspended.
	Operators map[string]bool
}

var (
	// ErrNotFound means no account behind the target, or no suspension under the number.
	ErrNotFound    = errors.New("moderation: not found")
	ErrOperator    = errors.New("moderation: target is an operator")
	ErrHandleTaken = errors.New("moderation: original handle is taken")
)

// Target is an account as an operator checks it before suspending it.
type Target struct {
	Owner string `json:"owner"`
	// Handle is the handle the account chose, kept while it is suspended; "" for an account deleted before.
	Handle string `json:"handle"`
	// Deleted tells an account deleted before its suspension.
	Deleted   bool      `json:"deleted"`
	Operator  bool      `json:"operator"`
	CreatedAt time.Time `json:"createdAt"`
	// Problems, Posts and Contests are what suspending would take down now.
	Problems    int `json:"problems"`
	Posts       int `json:"posts"`
	Contests    int `json:"contests"`
	Submissions int `json:"submissions"`
	// Suspension is the number of the suspension in force, or 0.
	Suspension int64 `json:"suspension"`
}

// Outcome is what a suspension or a lift did.
type Outcome struct {
	Number int64  `json:"number"`
	Owner  string `json:"owner"`
	// Handle is the handle the account chose; "" for an account deleted before.
	Handle string `json:"handle"`
	// Already tells that the account was suspended, or the suspension lifted, before.
	Already bool `json:"already"`
	// Problems, Posts and Contests count what this call took down, or for a lift, the contests it showed again.
	Problems int `json:"problems"`
	Posts    int `json:"posts"`
	Contests int `json:"contests"`
}

// takenProblems is the condition on problem_drafts d of the owner $1's problems that a suspension takes down: all but
// those in a contest someone else owns, which stay as that contest set them.
const takenProblems = `d.owner_id=$1 AND NOT EXISTS(SELECT 1 FROM contest_problems cp JOIN contests c ON c.id=cp.contest_id WHERE cp.problem_id=d.id AND c.owner_id<>$1)`

// owners finds the owner behind each kind of target. A suspended account's handle is in its record, since its profile
// shows a placeholder; the profile wins if both name one.
var owners = map[string]string{
	"handle":  `SELECT COALESCE((SELECT owner_id FROM user_profiles WHERE handle=$1),(SELECT owner_id FROM account_suspensions WHERE handle=$1 AND lifted_at IS NULL))`,
	"problem": `SELECT owner_id FROM problem_drafts WHERE id=$1::uuid`,
	"post":    `SELECT owner_id FROM blog_posts WHERE id=$1::uuid`,
	"contest": `SELECT owner_id FROM contests WHERE id=$1::uuid`,
}

// Resolve finds the account behind a target that ParseTarget reads. The submissions counted are those the public
// lists can show, without sample checks and authoring runs.
func (s *Store) Resolve(ctx context.Context, target string) (Target, error) {
	var t Target
	kind, value, ok := ParseTarget(target)
	if !ok {
		return t, ErrNotFound
	}
	var owner *string
	err := s.Pool.QueryRow(ctx, owners[kind], value).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && owner == nil) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	var handle string
	var kept *string
	var deleted bool
	err = s.Pool.QueryRow(ctx, `SELECT u.owner_id,u.handle,u.deleted_at IS NOT NULL,u.created_at,COALESCE(s.number,0),s.handle,
 (SELECT count(*) FROM problem_drafts d WHERE `+takenProblems+` AND d.published_draft IS NOT NULL),
 (SELECT count(*) FROM blog_posts WHERE owner_id=$1 AND published_title IS NOT NULL),
 (SELECT count(*) FROM contests WHERE owner_id=$1 AND hidden_at IS NULL),
 (SELECT count(*) FROM submissions WHERE owner_id=$1 AND NOT COALESCE((job->>'easyTest')::boolean,false)
  AND NOT COALESCE((job->>'generate')::boolean,false) AND NOT COALESCE((job->>'validate')::boolean,false))
 FROM user_profiles u LEFT JOIN account_suspensions s ON s.owner_id=u.owner_id AND s.lifted_at IS NULL WHERE u.owner_id=$1`, *owner).
		Scan(&t.Owner, &handle, &deleted, &t.CreatedAt, &t.Suspension, &kept, &t.Problems, &t.Posts, &t.Contests, &t.Submissions)
	if errors.Is(err, pgx.ErrNoRows) {
		return Target{}, ErrNotFound
	}
	if err != nil {
		return Target{}, err
	}
	switch {
	case t.Suspension != 0:
		t.Deleted = kept == nil
		if kept != nil {
			t.Handle = *kept
		}
	case deleted:
		t.Deleted = true
	default:
		t.Handle = handle
	}
	t.Operator = s.Operators[t.Owner]
	return t, nil
}

// Suspend suspends the account, or, if it is suspended already, takes down what it published since. It runs in one
// transaction, so a failed call changes nothing and can be run again.
func (s *Store) Suspend(ctx context.Context, owner string) (Outcome, error) {
	var out Outcome
	err := retry(ctx, func() (err error) {
		out, err = s.suspend(ctx, owner)
		return err
	})
	return out, err
}

func (s *Store) suspend(ctx context.Context, owner string) (Outcome, error) {
	out := Outcome{Owner: owner}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var handle string
	var deleted bool
	err = tx.QueryRow(ctx, `SELECT handle,deleted_at IS NOT NULL FROM user_profiles WHERE owner_id=$1 FOR UPDATE`, owner).Scan(&handle, &deleted)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return out, ErrNotFound
	case err != nil:
		return out, err
	case s.Operators[owner]:
		return out, ErrOperator
	}
	// Locking the record makes a lift of it either wait for this call or be seen as done.
	var kept *string
	err = tx.QueryRow(ctx, `SELECT number,handle FROM account_suspensions WHERE owner_id=$1 AND lifted_at IS NULL FOR UPDATE`, owner).Scan(&out.Number, &kept)
	switch {
	case err == nil:
		out.Already = true
	case !errors.Is(err, pgx.ErrNoRows):
		return out, err
	case deleted:
		// The profile of an account deleted before already looks deleted and holds nothing to keep.
		if err = tx.QueryRow(ctx, `INSERT INTO account_suspensions(owner_id) VALUES($1) RETURNING number`, owner).Scan(&out.Number); err != nil {
			return out, err
		}
	default:
		// Under the handle's lock, nobody can take the handle between the record keeping it and the profile letting it go.
		if _, err = tx.Exec(ctx, profiles.HandleLock, "handle:"+handle); err != nil {
			return out, err
		}
		if err = tx.QueryRow(ctx, `INSERT INTO account_suspensions(owner_id,handle,avatar,accounts) SELECT owner_id,handle,avatar,accounts FROM user_profiles WHERE owner_id=$1 RETURNING number`, owner).Scan(&out.Number); err != nil {
			return out, err
		}
		// The placeholder is the one a deletion gives (accounts.Store.Delete), so the account shows as a deleted user.
		suffix := make([]byte, 6)
		if _, err = rand.Read(suffix); err != nil {
			return out, err
		}
		if _, err = tx.Exec(ctx, `UPDATE user_profiles SET handle=$2,avatar='',accounts='{}',deleted_at=clock_timestamp(),version=version+1 WHERE owner_id=$1`, owner, "deleted_"+hex.EncodeToString(suffix)[:11]); err != nil {
			return out, err
		}
		kept = &handle
	}
	if kept != nil {
		out.Handle = *kept
	}
	// Contests before problems, in the order of contests.Store.Release, which publishes the problems of the contests it locks.
	tag, err := tx.Exec(ctx, `WITH shown AS (SELECT id FROM contests WHERE owner_id=$1 AND hidden_at IS NULL ORDER BY id FOR UPDATE)
 UPDATE contests c SET hidden_at=clock_timestamp() FROM shown WHERE c.id=shown.id`, owner)
	if err != nil {
		return out, err
	}
	out.Contests = int(tag.RowsAffected())
	// The columns problems.Store.Publish changes to take a problem down, which also cancels a reservation.
	if err = tx.QueryRow(ctx, `WITH taken AS (SELECT d.id,d.published_draft IS NOT NULL AS published FROM problem_drafts d
  WHERE `+takenProblems+` AND (d.published_draft IS NOT NULL OR d.scheduled_at IS NOT NULL) ORDER BY d.id FOR UPDATE),
 done AS (UPDATE problem_drafts d SET scheduled_at=NULL,scheduled_draft=NULL,scheduled_version=NULL,published_draft=NULL,published_version=0,published_at=NULL,version=d.version+1
  FROM taken WHERE d.id=taken.id RETURNING taken.published)
 SELECT count(*) FILTER (WHERE published) FROM done`, owner).Scan(&out.Problems); err != nil {
		return out, err
	}
	// A round's preview that loses its problem is selected again when it is next read.
	for _, statement := range []string{
		`DELETE FROM featured_applications f USING problem_drafts d WHERE d.id=f.problem_id AND d.owner_id=$1`,
		`DELETE FROM featured_previews f USING problem_drafts d WHERE d.id=f.problem_id AND d.owner_id=$1`,
	} {
		if _, err = tx.Exec(ctx, statement, owner); err != nil {
			return out, err
		}
	}
	// The columns posts.Store.Publish changes to take a post down.
	if tag, err = tx.Exec(ctx, `UPDATE blog_posts SET published_title=NULL,published_markdown=NULL,published_problem_ids='{}',published_tags='{}',published_version=0,published_at=NULL,version=version+1 WHERE owner_id=$1 AND published_title IS NOT NULL`, owner); err != nil {
		return out, err
	}
	out.Posts = int(tag.RowsAffected())
	return out, tx.Commit(ctx)
}

// Lift gives a suspended account its profile and contests back. Problems and posts stay down, as do reservations and
// 定期便 applications, for the owner to look over before publishing them again. If someone else holds the account's
// handle, nothing changes.
func (s *Store) Lift(ctx context.Context, number int64) (Outcome, error) {
	var out Outcome
	err := retry(ctx, func() (err error) {
		out, err = s.lift(ctx, number)
		return err
	})
	return out, err
}

func (s *Store) lift(ctx context.Context, number int64) (Outcome, error) {
	out := Outcome{Number: number}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var kept *string
	var lifted bool
	err = tx.QueryRow(ctx, `SELECT owner_id,handle,lifted_at IS NOT NULL FROM account_suspensions WHERE number=$1 FOR UPDATE`, number).Scan(&out.Owner, &kept, &lifted)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, err
	}
	if kept != nil {
		out.Handle = *kept
	}
	if lifted {
		out.Already = true
		return out, nil
	}
	if kept != nil {
		if _, err = tx.Exec(ctx, profiles.HandleLock, "handle:"+*kept); err != nil {
			return out, err
		}
		_, err = tx.Exec(ctx, `UPDATE user_profiles u SET handle=s.handle,avatar=s.avatar,accounts=s.accounts,deleted_at=NULL,version=u.version+1
 FROM account_suspensions s WHERE s.number=$1 AND u.owner_id=s.owner_id`, number)
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "user_profiles_handle_key" {
			return out, ErrHandleTaken
		}
		if err != nil {
			return out, err
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE account_suspensions SET lifted_at=clock_timestamp() WHERE number=$1`, number); err != nil {
		return out, err
	}
	tag, err := tx.Exec(ctx, `WITH hidden AS (SELECT id FROM contests WHERE owner_id=$1 AND hidden_at IS NOT NULL ORDER BY id FOR UPDATE)
 UPDATE contests c SET hidden_at=NULL FROM hidden WHERE c.id=hidden.id`, out.Owner)
	if err != nil {
		return out, err
	}
	out.Contests = int(tag.RowsAffected())
	return out, tx.Commit(ctx)
}

// Active lists the suspensions in force, the latest first.
func (s *Store) Active(ctx context.Context) ([]Outcome, error) {
	rows, err := s.Pool.Query(ctx, `SELECT number,owner_id,COALESCE(handle,'') FROM account_suspensions WHERE lifted_at IS NULL ORDER BY number DESC`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Outcome, error) {
		var o Outcome
		err := row.Scan(&o.Number, &o.Owner, &o.Handle)
		return o, err
	})
}

// retry runs a transaction again after a deadlock, waiting longer each time, as deleting an account does
// (accounts.Store.Delete): by then the other transaction has finished. Suspending locks the profile and then the
// record, and lifting the other way round.
func retry(ctx context.Context, run func() error) error {
	var err error
	for attempt := range 5 {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * 100 * time.Millisecond):
			}
		}
		err = run()
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "40P01" {
			return err
		}
	}
	return err
}
