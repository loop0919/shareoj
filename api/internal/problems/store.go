// Package problems persists problem drafts shared by authors and testers.
package problems

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"judge/api/internal/database"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrContestLocked = errors.New("problem is reserved for a contest")
	ErrNotFound      = errors.New("problem not found")
	ErrConflict      = errors.New("problem changed")
	ErrTestFile      = errors.New("invalid test file")
	// ErrIncomplete refuses a save that a published problem or a contest whose results are not final cannot take.
	ErrIncomplete = errors.New("problem misses what its destination requires")
	// ErrScoringLocked refuses a change of the scoring definition once a contest with the problem has started.
	ErrScoringLocked = errors.New("problem scoring is locked by a contest")
)

type Generator struct {
	Runtime  string `json:"runtime"`
	Source   string `json:"source"`
	Protocol string `json:"protocol,omitempty"`
}

func (g Generator) validJudgeProtocol(interactor bool) bool {
	return g.Protocol == "" || g.Protocol == "legacy" || (interactor && g.Protocol == "communication") ||
		(g.Protocol == "testlib" && (g.Runtime == "cpp23-gcc" || g.Runtime == "cpp23-clang"))
}

type Generators struct {
	Validation Generator `json:"validation,omitzero"`
	Input      Generator `json:"input"`
	Output     Generator `json:"output"`
}

// Scoring defines a partial-scoring problem (ADR 0025): "groups" gives a group its points when all of its cases are
// AC, and "aggregate" lets the aggregator decide each group's score. A problem without it is judged all-or-nothing.
type Scoring struct {
	Mode       string         `json:"mode"`
	Groups     []ScoringGroup `json:"groups"`
	Aggregator *Generator     `json:"aggregator,omitempty"`
}

// ScoringGroup is a named set of cases; the problem's full score is the sum of the points of its groups.
type ScoringGroup struct {
	Name   string `json:"name"`
	Points int    `json:"points"`
}

const (
	ScoringGroups    = "groups"
	ScoringAggregate = "aggregate"
)

// FullScore is the sum of the groups' points, and 0 without scoring.
func (s *Scoring) FullScore() int {
	total := 0
	if s != nil {
		for _, g := range s.Groups {
			total += g.Points
		}
	}
	return total
}

// SameDefinition reports whether two scorings define the same scores: the mode and the groups' names, points and
// order, which results refer to. Membership, test cases and the aggregator's code are not part of it (ADR 0025).
func (s *Scoring) SameDefinition(other *Scoring) bool {
	if s == nil || other == nil {
		return s == other
	}
	return s.Mode == other.Mode && slices.Equal(s.Groups, other.Groups)
}

// ScoringSummary is what readers see of a partially scored problem (ADR 0025): its full score and the points of its
// groups. The mode and the aggregator stay with the problem's editors.
type ScoringSummary struct {
	FullScore int            `json:"fullScore"`
	Groups    []ScoringGroup `json:"groups"`
}

// PublicScoring summarizes the draft's scoring for its readers, or returns nil for an all-or-nothing problem.
func (d Draft) PublicScoring() *ScoringSummary {
	if d.Scoring == nil {
		return nil
	}
	return &ScoringSummary{FullScore: d.Scoring.FullScore(), Groups: append([]ScoringGroup{}, d.Scoring.Groups...)}
}

// ErrorJudge is the setting of the judging mode that compares numeric tokens within an error. Unlike the other
// judging methods it carries no code. A nil MarginPercent means the default of 0.1, which is not stored.
type ErrorJudge struct {
	Mode          string  `json:"mode"`
	Epsilon       string  `json:"epsilon"`
	MarginPercent *string `json:"marginPercent,omitempty"`
}

type Draft struct {
	Difficulty    *int        `json:"difficulty"`
	Interactor    *Generator  `json:"interactor,omitempty"`
	RunTwice      *Generator  `json:"runTwice,omitempty"`
	ErrorJudge    *ErrorJudge `json:"errorJudge,omitempty"`
	IgnoreCase    bool        `json:"ignoreCase,omitempty"`
	Checker       *Generator  `json:"checker,omitempty"`
	Generators    *Generators `json:"generators,omitempty"`
	Scoring       *Scoring    `json:"scoring,omitempty"`
	Title         string      `json:"title"`
	Markdown      string      `json:"markdown"`
	Editorial     string      `json:"editorial,omitempty"`
	Tags          []string    `json:"tags,omitempty"`
	TimeLimitMS   string      `json:"timeLimitMs"`
	MemoryLimitMB string      `json:"memoryLimitMb"`
	TestCases     []TestCase  `json:"testCases,omitempty"`
}

type TestCase struct {
	IsSample   bool      `json:"isSample"`
	Name       string    `json:"name"`
	Input      string    `json:"input"`
	Output     string    `json:"output"`
	InputFile  *TestFile `json:"inputFile,omitempty"`
	OutputFile *TestFile `json:"outputFile,omitempty"`
	// Groups names the scoring groups the case belongs to. Names rather than positions let a job copy the cases as
	// they are.
	Groups []string `json:"groups,omitempty"`
}

type TestFile struct {
	ID      string `json:"id"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	Key     string `json:"key,omitempty"`
	Version string `json:"versionId,omitempty"`
}

type Problem struct {
	ReplacedRuntimes []RuntimeReplacement `json:"replacedRuntimes,omitempty"`
	ScheduledAt      *time.Time           `json:"scheduledAt,omitempty"`
	// The author also receives the problem's destinations and why it cannot go there.
	Readiness          *Readiness `json:"readiness,omitempty"`
	FeaturedPreference string     `json:"featuredPreference,omitempty"`
	ContestScheduled   bool       `json:"contestScheduled,omitempty"`
	EverPublished      bool       `json:"everPublished,omitempty"`
	Testers            []string   `json:"testers,omitempty"`
	// ContestEditors manage the problem through its contest, apart from the invited testers.
	ContestEditors   *ContestEditors `json:"contestEditors,omitempty"`
	ContestID        string          `json:"contestId,omitempty"`
	Author           string          `json:"author"`
	PublishedVersion int64           `json:"publishedVersion"`
	ID               string          `json:"id"`
	Version          int64           `json:"version"`
	UpdatedAt        time.Time       `json:"updatedAt"`
	Draft            Draft           `json:"draft"`
}

// ContestEditors are the setters, owner first, of the published contest that holds a problem. Until the contest's
// results are final they manage the problem like testers without an invitation, so the author can see who (ADR 0022).
type ContestEditors struct {
	ContestID string   `json:"contestId"`
	Title     string   `json:"title"`
	Setters   []string `json:"setters"`
}

// ContestRef names a contest whose setter manages the problem without being invited to test it, and the problem's
// author, so that a setter can tell another setter's problem from their own.
type ContestRef struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Author string `json:"author"`
}

type Summary struct {
	ScheduledAt        *time.Time `json:"scheduledAt,omitempty"`
	Readiness          *Readiness `json:"readiness,omitempty"`
	Draft              Draft      `json:"-"`
	FeaturedPreference string     `json:"featuredPreference,omitempty"`
	ContestScheduled   bool       `json:"contestScheduled,omitempty"`
	EverPublished      bool       `json:"everPublished"`
	ContestID          string     `json:"contestId,omitempty"`
	// ViaContest marks a tested problem that the viewer manages only as a setter of that contest.
	ViaContest *ContestRef `json:"viaContest,omitempty"`
	// Author is the handle of the problem's owner; only the tested list fills it.
	Author string `json:"author,omitempty"`
	// Partial marks a partially scored problem, whose full score becomes its points in a contest (ADR 0025).
	Partial          bool      `json:"partial,omitempty"`
	FullScore        int       `json:"fullScore,omitempty"`
	PublishedVersion int64     `json:"publishedVersion"`
	ID               string    `json:"id"`
	Title            string    `json:"title"`
	Difficulty       *int      `json:"difficulty"`
	UpdatedAt        time.Time `json:"updatedAt"`
	// PublishedAt is when the published version went out; an unpublished problem has none.
	PublishedAt *time.Time `json:"publishedAt,omitempty"`
	// CreatedAt is when the problem was first saved. Only its owner and testers read these lists.
	CreatedAt time.Time `json:"createdAt"`
}

type Cursor struct {
	UpdatedAt time.Time `json:"updatedAt"`
	ID        string    `json:"id"`
}

// ContentRules are the runtimes that the content rules of a save judge against (ADR 0021).
type ContentRules struct {
	KnownRuntimes, EnabledRuntimes []string
}

type Store struct{ pool *pgxpool.Pool }

func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

func Open(ctx context.Context, url string) (*Store, error) {
	pool, err := database.Open(ctx, url)
	if err != nil {
		return nil, err
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Pool() *pgxpool.Pool               { return s.pool }
func (s *Store) Close()                            { s.pool.Close() }
func (s *Store) Migrate(ctx context.Context) error { return database.Migrate(ctx, s.pool) }

// problemColumns are what scan reads, in its order. Their subqueries refer to problem_drafts by name, so a query that
// reads them leaves the table without an alias.
const problemColumns = `id, version, updated_at, draft, published_version,COALESCE((SELECT handle FROM user_profiles WHERE owner_id=problem_drafts.owner_id),''),COALESCE((SELECT contest_id::text FROM contest_problems WHERE problem_id=problem_drafts.id),''),scheduled_at`

func scan(row pgx.Row) (Problem, error) {
	var p Problem
	var data []byte
	err := row.Scan(&p.ID, &p.Version, &p.UpdatedAt, &data, &p.PublishedVersion, &p.Author, &p.ContestID, &p.ScheduledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	err = json.Unmarshal(data, &p.Draft)
	return p, err
}

func (s *Store) Get(ctx context.Context, owner, id string) (Problem, error) {
	p, err := scan(s.pool.QueryRow(ctx, `SELECT `+problemColumns+` FROM problem_drafts WHERE can_manage_problem(id,$1) AND id=$2`, owner, id))
	if err != nil {
		return p, err
	}
	if p.Testers, err = s.Testers(ctx, id); err != nil {
		return p, err
	}
	p.ContestEditors, err = s.contestEditors(ctx, id)
	return p, err
}

func (s *Store) contestEditors(ctx context.Context, id string) (*ContestEditors, error) {
	var e ContestEditors
	var owner string
	err := s.pool.QueryRow(ctx, `SELECT c.id::text,c.title,u.handle,ARRAY(SELECT su.handle FROM contest_setters cs JOIN user_profiles su ON su.owner_id=cs.owner_id
  WHERE cs.contest_id=c.id AND cs.left_at IS NULL ORDER BY cs.created_at,cs.owner_id)
 FROM contest_problems cp JOIN contests c ON c.id=cp.contest_id JOIN user_profiles u ON u.owner_id=c.owner_id
 WHERE cp.problem_id=$1 AND NOT contest_results_final(c)`, id).Scan(&e.ContestID, &e.Title, &owner, &e.Setters)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e.Setters = append([]string{owner}, e.Setters...)
	return &e, nil
}

// List returns at most 51 rows; the HTTP layer exposes 50 and a next cursor.
func (s *Store) List(ctx context.Context, owner string, cursor *Cursor) ([]Summary, error) {
	return s.list(ctx, owner, cursor, false)
}

func (s *Store) ListTesting(ctx context.Context, owner string, cursor *Cursor) ([]Summary, error) {
	return s.list(ctx, owner, cursor, true)
}

// Both lists select these columns, then the three columns of ViaContest and the owner's handle, which the owned list leaves NULL.
const summaryColumns = `id, draft, updated_at, created_at, CASE WHEN published_draft IS NOT NULL THEN published_at END, published_version,ever_published,COALESCE((SELECT contest_id::text FROM contest_problems WHERE problem_id=problem_drafts.id),''),scheduled_at,COALESCE((SELECT preference FROM featured_applications WHERE problem_id=problem_drafts.id),''),EXISTS(SELECT 1 FROM contest_problems cp JOIN contests c ON c.id=cp.contest_id WHERE cp.problem_id=problem_drafts.id AND NOT c.released)`

const ownedSummaries = `SELECT ` + summaryColumns + `,NULL::text,NULL::text,NULL::text,NULL::text FROM problem_drafts WHERE owner_id=$1`

// Setters of a published contest test its problems until the results are final, without an invitation. The
// subquery only narrows the candidates; can_manage_problem decides, so the list never shows what opens as 404.
const testedSummaries = `SELECT ` + summaryColumns + `,via.via_id,via.via_title,via.via_author,(SELECT handle FROM user_profiles u WHERE u.owner_id=problem_drafts.owner_id) FROM problem_drafts
 LEFT JOIN LATERAL (SELECT c.id::text AS via_id,c.title AS via_title,u.handle AS via_author FROM contest_problems cp JOIN contests c ON c.id=cp.contest_id
  JOIN user_profiles u ON u.owner_id=problem_drafts.owner_id
  WHERE cp.problem_id=problem_drafts.id AND NOT EXISTS(SELECT 1 FROM problem_testers t WHERE t.problem_id=problem_drafts.id AND t.owner_id=$1)) via ON true
 WHERE owner_id<>$1 AND id IN (SELECT t.problem_id FROM problem_testers t WHERE t.owner_id=$1
  UNION ALL SELECT cp.problem_id FROM contest_problems cp JOIN contests c ON c.id=cp.contest_id WHERE NOT contest_results_final(c) AND contest_setter(c.id,$1))
 AND can_manage_problem(id,$1)`

func (s *Store) list(ctx context.Context, owner string, cursor *Cursor, testing bool) ([]Summary, error) {
	query := ownedSummaries
	if testing {
		query = testedSummaries
	}
	args := []any{owner}
	if cursor != nil {
		query += ` AND (updated_at, id) < ($2, $3::uuid)`
		args = append(args, cursor.UpdatedAt, cursor.ID)
	}
	rows, err := s.pool.Query(ctx, query+` ORDER BY updated_at DESC, id DESC LIMIT 51`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Summary, error) {
		var p Summary
		var data []byte
		var via ContestRef
		var viaID, viaTitle, viaAuthor, author *string
		if err := row.Scan(&p.ID, &data, &p.UpdatedAt, &p.CreatedAt, &p.PublishedAt, &p.PublishedVersion, &p.EverPublished, &p.ContestID, &p.ScheduledAt, &p.FeaturedPreference, &p.ContestScheduled, &viaID, &viaTitle, &viaAuthor, &author); err != nil {
			return p, err
		}
		if viaID != nil && viaTitle != nil && viaAuthor != nil {
			via.ID, via.Title, via.Author = *viaID, *viaTitle, *viaAuthor
			p.ViaContest = &via
		}
		if author != nil {
			p.Author = *author
		}
		err := json.Unmarshal(data, &p.Draft)
		p.Title, p.Difficulty = p.Draft.Title, p.Draft.Difficulty
		p.Partial, p.FullScore = p.Draft.Scoring != nil, p.Draft.Scoring.FullScore()
		return p, err
	})
}

// ApplicationCount counts the author's 定期便 applications.
func (s *Store) ApplicationCount(ctx context.Context, owner string) (int, error) {
	var count int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM featured_applications a JOIN problem_drafts d ON d.id=a.problem_id WHERE d.owner_id=$1`, owner).Scan(&count)
	return count, err
}

// State reads what readiness needs beyond the draft; ErrNotFound unless owner is the author.
func (s *Store) State(ctx context.Context, owner, id string) (ProblemState, error) {
	var state ProblemState
	err := s.pool.QueryRow(ctx, `SELECT published_version>0, ever_published, scheduled_at IS NOT NULL,
  EXISTS(SELECT 1 FROM contest_problems WHERE problem_id=d.id),
  EXISTS(SELECT 1 FROM contest_problems cp JOIN contests c ON c.id=cp.contest_id WHERE cp.problem_id=d.id AND NOT c.released),
  COALESCE((SELECT preference FROM featured_applications WHERE problem_id=d.id),''),
  (SELECT count(*) FROM featured_applications a JOIN problem_drafts o ON o.id=a.problem_id WHERE o.owner_id=$1 AND a.problem_id<>d.id)
  FROM problem_drafts d WHERE d.owner_id=$1 AND d.id=$2`, owner, id).Scan(
		&state.Published, &state.EverPublished, &state.Scheduled, &state.InContest, &state.ContestScheduled, &state.FeaturedPreference, &state.OtherApplications)
	if errors.Is(err, pgx.ErrNoRows) {
		return state, ErrNotFound
	}
	return state, err
}

// SummaryState derives the state of a listed problem; applications is the author's total.
func SummaryState(p Summary, applications int) ProblemState {
	state := ProblemState{
		Scheduled: p.ScheduledAt != nil, Published: p.PublishedVersion > 0, EverPublished: p.EverPublished, InContest: p.ContestID != "",
		ContestScheduled: p.ContestScheduled, FeaturedPreference: p.FeaturedPreference, OtherApplications: applications,
	}
	if p.FeaturedPreference != "" {
		state.OtherApplications--
	}
	return state
}

// Save writes the draft and copies it into the contest that holds the problem. Once that contest has started, the
// scoring definition stays as it is (ADR 0025); before, the contest's points follow a partial problem's full score.
// With rules, a published or scheduled problem and one in a contest whose results are not final must also meet the
// content rules, since saving updates those copies too; setup code that writes test data leaves them out.
func (s *Store) Save(ctx context.Context, owner, id string, version int64, draft Draft, rules ...ContentRules) (Problem, error) {
	if err := validateTestFiles(ctx, s.pool.Query, owner, id, draft.TestCases); err != nil {
		return Problem{}, err
	}
	draft.TestCases = slices.Clone(draft.TestCases)
	for i := range draft.TestCases {
		c := &draft.TestCases[i]
		c.Input, c.Output = NormalizeTestData(c.Input), NormalizeTestData(c.Output)
	}
	data, err := json.Marshal(draft)
	if err != nil {
		return Problem{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Problem{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var p Problem
	if version == 0 {
		if err = database.ConsumeCreationQuota(ctx, tx, owner, "problem"); err != nil {
			return p, err
		}
		p, err = scan(tx.QueryRow(ctx, `INSERT INTO problem_drafts (id, owner_id, draft) VALUES ($1, $2, $3) ON CONFLICT (id) DO NOTHING RETURNING `+problemColumns, id, owner, data))
	} else {
		// Lock the contest that holds the problem before the problem, in the order of a contest save. Submissions
		// being created hold the contest FOR SHARE, so none of them meets a scoring change that this save makes
		// before the start with the previous definition (ADR 0025).
		if _, err = tx.Exec(ctx, `SELECT 1 FROM contest_problems cp JOIN contests c ON c.id=cp.contest_id
 WHERE cp.problem_id=$1 AND can_manage_problem(cp.problem_id,$2) FOR NO KEY UPDATE OF c`, id, owner); err != nil {
			return Problem{}, err
		}
		p, err = scan(tx.QueryRow(ctx, `UPDATE problem_drafts SET draft=$4,
 scheduled_draft=CASE WHEN scheduled_at IS NOT NULL THEN $4::jsonb ELSE NULL END,
 scheduled_version=CASE WHEN scheduled_at IS NOT NULL THEN version+1 ELSE NULL END,
 published_draft=CASE WHEN published_draft IS NOT NULL THEN $4::jsonb ELSE NULL END, published_version=CASE WHEN published_draft IS NOT NULL THEN version+1 ELSE 0 END, version=version+1, updated_at=clock_timestamp() WHERE can_manage_problem(id,$1) AND id=$2 AND version=$3 RETURNING `+problemColumns, owner, id, version, data))
	}
	var started bool
	if err == nil && version != 0 {
		started, err = checkSave(ctx, tx, id, p.PublishedVersion > 0 || p.ScheduledAt != nil, draft, rules)
	}
	if err == nil {
		// Contest saves also lock the source problem before changing contest_problems.
		// Keep statement, judging settings and version atomic for new submissions.
		var full *int
		if total := draft.Scoring.FullScore(); draft.Scoring != nil && total >= 1 && !started {
			full = &total
		}
		p.ContestID = ""
		// The points follow the start that checkSave judged: reading the clock again here could keep the old points
		// with a scoring change that the lock let through just before the start.
		err = tx.QueryRow(ctx, `UPDATE contest_problems cp SET draft=$2,problem_version=$3,points=COALESCE($4::integer,cp.points)
 WHERE cp.problem_id=$1 RETURNING cp.contest_id::text`, id, data, p.Version, full).Scan(&p.ContestID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return Problem{}, err
		}
		err = tx.Commit(ctx)
	}

	if !errors.Is(err, ErrNotFound) {
		return p, err
	}
	_ = tx.Rollback(ctx)
	if _, getErr := s.Get(ctx, owner, id); getErr != nil {
		return Problem{}, getErr
	}
	return Problem{}, ErrConflict
}

// checkSave runs after the problem row is locked, so a contest cannot take the problem in between. The contest's copy
// still holds the previous draft, and its scoring is what the started contest judges with. It reports whether the
// contest had started, so that the contest's points follow the same reading of the clock.
func checkSave(ctx context.Context, tx pgx.Tx, id string, publishedOrScheduled bool, draft Draft, rules []ContentRules) (bool, error) {
	var previous []byte
	var started, final bool
	err := tx.QueryRow(ctx, `SELECT cp.draft->'scoring',c.starts_at<=clock_timestamp(),contest_results_final(c)
 FROM contest_problems cp JOIN contests c ON c.id=cp.contest_id WHERE cp.problem_id=$1`, id).Scan(&previous, &started, &final)
	inContest := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if started {
		var scoring *Scoring
		if previous != nil {
			if err = json.Unmarshal(previous, &scoring); err != nil {
				return false, err
			}
		}
		if !scoring.SameDefinition(draft.Scoring) {
			return false, ErrScoringLocked
		}
	}
	for _, r := range rules {
		if (publishedOrScheduled || (inContest && !final)) && !Publishable(draft, r.KnownRuntimes, r.EnabledRuntimes) {
			return false, ErrIncomplete
		}
	}
	return started, nil
}

func validateTestFiles(ctx context.Context, query func(context.Context, string, ...any) (pgx.Rows, error), owner, problemID string, cases []TestCase) error {
	want := make(map[string]TestFile)
	for _, c := range cases {
		for _, file := range []*TestFile{c.InputFile, c.OutputFile} {
			if file == nil {
				continue
			}
			if previous, ok := want[file.ID]; ok && previous != *file {
				return ErrTestFile
			}
			want[file.ID] = *file
		}
	}
	if len(want) == 0 {
		return nil
	}
	ids := make([]string, 0, len(want))
	for id := range want {
		ids = append(ids, id)
	}
	rows, err := query(ctx, `SELECT id::text,size,sha256 FROM test_files WHERE (owner_id=$1 OR can_manage_problem(problem_id,$1)) AND problem_id=$2 AND ready AND id::text=ANY($3::text[])`, owner, problemID, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, sha string
		var size int64
		if err = rows.Scan(&id, &size, &sha); err != nil {
			return err
		}
		file := want[id]
		if file.Size != size || file.SHA256 != sha || file.Key != "" || file.Version != "" {
			return ErrTestFile
		}
		delete(want, id)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if len(want) != 0 {
		return ErrTestFile
	}
	return nil
}

func (s *Store) Delete(ctx context.Context, owner, id string, version int64) error {
	result, err := s.pool.Exec(ctx, `DELETE FROM problem_drafts WHERE can_manage_problem(id,$1) AND id=$2 AND version=$3`, owner, id, version)
	if err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23503" {
			return ErrContestLocked
		}
		return err
	}
	if result.RowsAffected() == 1 {
		return nil
	}
	if _, err := s.Get(ctx, owner, id); err != nil {
		return err
	}
	return ErrConflict
}
