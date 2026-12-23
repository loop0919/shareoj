// Package submissions stores submissions and their immutable inputs.
package submissions

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"judge/api/internal/problems"
)

var ErrParticipationRequired = errors.New("contest participation required")

var ErrNotReady = errors.New("problem is not ready for judging")

// ErrUnscored reports a result without scores for a partial-scoring job, which a judge older than ADR 0025 sends.
var ErrUnscored = errors.New("partial-scoring result without scores")

// ErrUnmarkedRunTwice reports a result without the run-twice mark for a run-twice job, which a worker older than ADR
// 0036 sends after judging the job as a plain problem.
var ErrUnmarkedRunTwice = errors.New("run-twice result without the worker's mark")

// ErrUnmarkedErrorJudge reports a result without the error-judge mark for an error-judge job, which a worker older
// than the error judge sends after comparing the output exactly.
var ErrUnmarkedErrorJudge = errors.New("error-judge result without the worker's mark")

// ErrUnmarkedIgnoreCase reports a worker that may have compared case-sensitively.
var ErrUnmarkedIgnoreCase = errors.New("case-insensitive result without the worker's mark")

type Case = problems.TestCase

const GenerationOutputLimit = 512 << 20

type Job struct {
	Runtime             string                                                    `json:"-"` // Set from the immutable submission row by the local worker.
	EasyTest            bool                                                      `json:"easyTest,omitempty"`
	Interactor          *problems.Generator                                       `json:"interactor,omitempty"`
	RunTwice            *problems.Generator                                       `json:"runTwice,omitempty"`
	ErrorJudge          *problems.ErrorJudge                                      `json:"errorJudge,omitempty"`
	IgnoreCase          bool                                                      `json:"ignoreCase,omitempty"`
	Checker             *problems.Generator                                       `json:"checker,omitempty"`
	GenerationBaseBytes int64                                                     `json:"generationBaseBytes,omitempty"`
	GenerationPrefix    string                                                    `json:"generationPrefix,omitempty"`
	SaveOutput          func(context.Context, []byte) (*problems.TestFile, error) `json:"-"`
	LoadFile            func(context.Context, *problems.TestFile) (string, error) `json:"-"`
	Validate            bool                                                      `json:"validate,omitempty"`
	Generate            bool                                                      `json:"generate,omitempty"`
	Image               string                                                    `json:"image"`
	TimeLimitMS         int                                                       `json:"timeLimitMs"`
	MemoryLimitMB       int                                                       `json:"memoryLimitMb"`
	Cases               []Case                                                    `json:"cases"`
	Scoring             *problems.Scoring                                         `json:"scoring,omitempty"`
	// AcceptPoints marks a sample check of an aggregate-mode problem: the worker reads case scores and accepts
	// quitp as in a scored run, but keeps no score (ADR 0025).
	AcceptPoints bool `json:"acceptPoints,omitempty"`
}

// Sample previews share a 24 KiB budget so escaped JSON fits in the result queue.
const SamplePreviewBudget = 24 << 10

type TextPreview struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

type SampleDetails struct {
	Input          TextPreview `json:"input"`
	ExpectedOutput TextPreview `json:"expectedOutput"`
	ActualOutput   TextPreview `json:"actualOutput"`
}

type CaseResult struct {
	CheckerLog    *TextPreview       `json:"checkerLog,omitempty" hidden:"true"`
	SampleDetails *SampleDetails     `json:"sampleDetails,omitempty" hidden:"true"`
	OutputFile    *problems.TestFile `json:"outputFile,omitempty" hidden:"true"`
	Output        *string            `json:"output,omitempty" hidden:"true"`
	Name          string             `json:"name"`
	Verdict       string             `json:"verdict"`
	CPUTimeMS     *float64           `json:"cpuTimeMs,omitempty"`
	WallTimeMS    *float64           `json:"wallTimeMs,omitempty"`
	MemoryBytes   *int64             `json:"memoryBytes,omitempty"`
	// Score is the case score the judge program returned in an aggregate-mode problem, not multiplied by 100. It
	// may exceed 2^53.
	Score *int64 `json:"score,omitempty"`
}

type Result struct {
	CPUTimeMS   *float64     `json:"cpuTimeMs,omitempty"`
	MemoryBytes *int64       `json:"memoryBytes,omitempty"`
	Interactive bool         `json:"interactive,omitempty" hidden:"true"`
	CheckerLog  string       `json:"checkerLog,omitempty" hidden:"true"`
	Cases       []CaseResult `json:"cases,omitempty"`
	// CaseVerdicts counts the cases by verdict. It stands in for Cases while a contest or a 定期便 round keeps the
	// case results from the viewer (casesHidden), and is never stored.
	CaseVerdicts map[string]int `json:"caseVerdicts,omitempty" doc:"結果ごとのケース数。ケース別結果を返さない間だけ、casesの代わりに返します。"`
	Verdict      string         `json:"verdict"`
	Passed       int            `json:"passed"`
	Total        int            `json:"total"`
	CompileLog   string         `json:"compileLog,omitempty" hidden:"true"`
	// Scoring is present only for a partial-scoring problem. Results without it are all-or-nothing (ADR 0025).
	Scoring *SubmissionScore `json:"scoring,omitempty"`
	// RunTwice is the worker's mark on every non-JE result of a run-twice job (ADR 0036). FinishAttempt checks it
	// against the job and never stores it.
	RunTwice bool `json:"runTwice,omitempty" hidden:"true"`
	// ErrorJudge is the worker's mark on every non-JE result of an error-judge job. FinishAttempt checks it against the
	// job and never stores it.
	ErrorJudge bool `json:"errorJudge,omitempty" hidden:"true"`
	IgnoreCase bool `json:"ignoreCase,omitempty" hidden:"true"`
}

// MaxCaseScore bounds a case score, so that raw scores such as query counts reach the aggregator as they are.
const MaxCaseScore = 1_000_000_000_000_000_000

// SubmissionScore holds a submission's score in hundredths, so that sums and comparisons never use floating point.
type SubmissionScore struct {
	Score    int64        `json:"score"`
	MaxScore int64        `json:"maxScore"`
	Groups   []GroupScore `json:"groups,omitempty"`
}

// GroupScore is one group's score in hundredths, in the order of the job's groups. Name and Cases (0-based positions
// in the job's cases) come from the job, so a result needs nothing else to show its group table.
type GroupScore struct {
	Name     string `json:"name"`
	Score    int64  `json:"score"`
	MaxScore int64  `json:"maxScore"`
	Cases    []int  `json:"cases"`
}

// casesHidden is a column telling whether the viewer must not read the result case by case. Case names hint at the
// tests, so a running contest and a 定期便 round in progress (problem_tags_hidden) give only the count of each verdict.
// Those who manage the problem and the contest's staff read the cases throughout. A sample check runs only the samples,
// which the statement shows. viewer is the viewer's ID as an SQL expression.
func casesHidden(viewer string) string {
	return `(NOT COALESCE((submissions.job->>'easyTest')::boolean,false) AND NOT can_manage_problem(submissions.problem_id,` + viewer + `) AND (
 problem_tags_hidden(submissions.problem_id) OR EXISTS(SELECT 1 FROM contests running
  WHERE running.id=submissions.contest_id AND statement_timestamp()<running.ends_at AND NOT contest_staff(running.id,` + viewer + `))))`
}

// hideCases replaces the case results with the count of each verdict and empties the groups' case lists, which point
// into them. The usage summary and the scores stay.
func (s *Submission) hideCases() {
	r := s.Result
	if r == nil {
		return
	}
	r.CaseVerdicts = map[string]int{}
	for _, c := range r.Cases {
		r.CaseVerdicts[c.Verdict]++
	}
	r.Cases = nil
	if r.Scoring != nil {
		for i := range r.Scoring.Groups {
			r.Scoring.Groups[i].Cases = []int{}
		}
	}
}

// Summaries use the maximum measured value across cases, not the sum.
func (r *Result) summarizeUsage() {
	r.CPUTimeMS, r.MemoryBytes = nil, nil
	for _, c := range r.Cases {
		if c.CPUTimeMS != nil && (r.CPUTimeMS == nil || *c.CPUTimeMS > *r.CPUTimeMS) {
			r.CPUTimeMS = c.CPUTimeMS
		}
		if c.MemoryBytes != nil && (r.MemoryBytes == nil || *c.MemoryBytes > *r.MemoryBytes) {
			r.MemoryBytes = c.MemoryBytes
		}
	}
}

type Progress struct {
	Verdict   string `json:"verdict,omitempty"`
	Phase     string `json:"phase"`
	Completed int    `json:"completed"`
	Total     int    `json:"total"`
}

type Submission struct {
	Author         string     `json:"author"`
	ContestID      string     `json:"contestId,omitempty"`
	ProblemIndex   *int       `json:"problemIndex,omitempty"` // position in the contest, set only with ContestID
	EasyTest       bool       `json:"easyTest"`
	ID             string     `json:"id"`
	ProblemID      string     `json:"problemId"`
	ProblemVersion int64      `json:"problemVersion"`
	ProblemTitle   string     `json:"problemTitle"`
	Runtime        string     `json:"runtime"`
	Source         string     `json:"source,omitempty"`
	SourceBytes    int        `json:"sourceBytes"`
	Status         string     `json:"status"`
	Result         *Result    `json:"result"`
	Progress       *Progress  `json:"progress"`
	CreatedAt      time.Time  `json:"createdAt"`
	RejudgedAt     *time.Time `json:"rejudgedAt,omitempty"`
}

type Store struct{ Pool *pgxpool.Pool }

const columns = `id,problem_id,problem_version,problem_title,runtime,source,status,result,created_at,progress,COALESCE((job->>'easyTest')::boolean,false),COALESCE(contest_id::text,''),(SELECT handle FROM user_profiles WHERE user_profiles.owner_id=submissions.owner_id),(SELECT position FROM contest_problems cp WHERE cp.contest_id=submissions.contest_id AND cp.problem_id=submissions.problem_id),rejudged_at`

// scan reads the columns, then any extra columns selected after them into extra.
func scan(row pgx.Row, extra ...any) (Submission, error) {
	var s Submission
	var result, progress []byte
	err := row.Scan(append([]any{&s.ID, &s.ProblemID, &s.ProblemVersion, &s.ProblemTitle, &s.Runtime, &s.Source, &s.Status, &result, &s.CreatedAt, &progress, &s.EasyTest, &s.ContestID, &s.Author, &s.ProblemIndex, &s.RejudgedAt}, extra...)...)
	s.SourceBytes = len(s.Source)
	if err == nil && result != nil {
		err = json.Unmarshal(result, &s.Result)
		if err == nil && s.Result != nil {
			s.Result.summarizeUsage()
		}
	}
	if err == nil && progress != nil {
		err = json.Unmarshal(progress, &s.Progress)
	}
	return s, err
}

// RunInput identifies a submission and the immutable runtime configuration.
type RunInput struct {
	Owner, ID, ProblemID, Source, Image, Runtime string
	EasyTest                                     bool
	ContestID                                    string
	CheckerRuntimes                              []string
}

// localRuntimes lists, for an SQL IN, the runtimes the local Docker judge takes.
const localRuntimes = `('cpp17-local','cpp23-gcc-local','python314-local')`

// judgeFields lists the pairs of a job that tell the judge how to judge: the judge code and the limits, read from
// draft, an SQL expression for the draft. CreateRun and Rejudge build the job with them, so a rejudge judges like a new
// submission.
func judgeFields(draft string) string {
	return `'checker',` + draft + `->'checker','interactor',` + draft + `->'interactor','runTwice',` + draft + `->'runTwice','errorJudge',` + draft + `->'errorJudge',
  'ignoreCase',` + draft + `->'ignoreCase',
  'timeLimitMs',(` + draft + `->>'timeLimitMs')::int,'memoryLimitMb',(` + draft + `->>'memoryLimitMb')::int`
}

// judgeReady holds the conditions under which the judge can run a draft. CreateRun and Rejudge share them, so a
// rejudge never queues a draft that a new submission refuses. The case-count bounds (1 to 100) stay with each caller,
// written two ways there, and the callers must keep them equivalent. They are ANDed for a WHERE clause, placed after an AND.
// draft, runtime and checkerRuntimes are SQL expressions for the draft, the submission runtime and the text[] of judge
// code runtimes. The local Docker judge takes no interactor; the legacy cpp17-local takes only a cpp17
// checker. sampleCheck is a boolean SQL expression that waives the scoring conditions,
// as a sample never scores.
// Scoring without groups, or an aggregate one without its aggregator, waits like missing judge code, since the judge
// would turn every run into JE. Publication follows problems.ContentIssues, a separate rule.
func judgeReady(draft, runtime, checkerRuntimes, sampleCheck string) string {
	// unset holds for a key the draft lacks and for one it sets to null.
	unset := func(key string) string {
		return `COALESCE(` + draft + `->'` + key + `','null'::jsonb) = 'null'::jsonb`
	}
	return `(` + draft + `->>'memoryLimitMb')::int BETWEEN 1 AND
    CASE WHEN ` + draft + `->'interactor'->>'protocol'='communication' THEN 256 ELSE 512 END
  AND (COALESCE(` + draft + `->>'ignoreCase','false')='false' OR
    (` + unset("checker") + ` AND ` + unset("interactor") + ` AND ` + unset("runTwice") + `))
  AND (` + unset("checker") + ` OR
    (` + unset("errorJudge") + ` AND
     ` + draft + `->'checker'->>'runtime'=ANY(` + checkerRuntimes + `) AND
     length(btrim(` + draft + `->'checker'->>'source', E' \t\r\n'))>0 AND
     (` + runtime + ` <> 'cpp17-local' OR ` + draft + `->'checker'->>'runtime'='cpp17')))
  AND (` + runtime + ` NOT IN ('cpp23-gcc-local','python314-local') OR
    ` + unset("checker") + ` OR
    ` + draft + `->'checker'->>'runtime' IN ('cpp23-gcc','python314'))
  AND (` + unset("interactor") + ` OR
    (` + runtime + ` NOT IN ` + localRuntimes + ` AND ` + unset("checker") + ` AND
     ` + unset("runTwice") + ` AND
     ` + unset("errorJudge") + ` AND
     ` + draft + `->'interactor'->>'runtime'=ANY(` + checkerRuntimes + `) AND
     length(btrim(` + draft + `->'interactor'->>'source', E' \t\r\n'))>0))
  AND (` + unset("runTwice") + ` OR
    (` + runtime + ` NOT IN ` + localRuntimes + ` AND ` + unset("checker") + ` AND
     ` + unset("interactor") + ` AND
     ` + unset("errorJudge") + ` AND
     ` + draft + `->'runTwice'->>'runtime'=ANY(` + checkerRuntimes + `) AND
     length(btrim(` + draft + `->'runTwice'->>'source', E' \t\r\n'))>0))
  AND (` + unset("errorJudge") + ` OR
    (` + runtime + ` NOT IN ` + localRuntimes + ` AND
     ` + unset("checker") + ` AND
     ` + unset("interactor") + ` AND
     ` + unset("runTwice") + `))
  AND (` + sampleCheck + ` OR ` + unset("scoring") + ` OR
    (CASE WHEN jsonb_typeof(` + draft + `->'scoring'->'groups')='array' THEN jsonb_array_length(` + draft + `->'scoring'->'groups') ELSE 0 END > 0 AND
     (` + draft + `->'scoring'->>'mode' <> 'aggregate' OR
     (` + draft + `->'scoring'->'aggregator'->>'runtime'=ANY(` + checkerRuntimes + `) AND
      length(btrim(` + draft + `->'scoring'->'aggregator'->>'source', E' \t\r\n'))>0))))`
}

// CreateRun pins the selected problem version and cases in the insertion statement. A sample check never scores, so
// its job has no scoring (ADR 0025).
func (s *Store) CreateRun(ctx context.Context, in RunInput) (Submission, error) {
	owner, id, problemID, source, image, runtime := in.Owner, in.ID, in.ProblemID, in.Source, in.Image, in.Runtime
	easyTest, contestID, checkerRuntimes := in.EasyTest, in.ContestID, in.CheckerRuntimes

	if len(checkerRuntimes) == 0 {
		checkerRuntimes = []string{"cpp17"}
	}
	tx, err := s.beginSubmission(ctx, owner, easyTest, false)
	if err != nil {
		return Submission{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	query := tx.QueryRow
	if contestID != "" {
		// A hidden contest takes no submissions, as one that does not exist.
		var locked string
		err = tx.QueryRow(ctx, `SELECT id FROM contests WHERE id=$1 AND hidden_at IS NULL FOR SHARE`, contestID).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return Submission{}, ErrNotReady
		}
		if err != nil {
			return Submission{}, err
		}
		// A move from an individual registration into a team locks this row and checks that the contest has not
		// started. Holding it here orders the two: the submission waits and is the team's, or the move waits and is
		// refused, so an individual's submission never counts for a team (ADR 0024).
		if _, err = tx.Exec(ctx, `SELECT 1 FROM contest_participants WHERE contest_id=$1 AND owner_id=$2 FOR SHARE`, contestID, owner); err != nil {
			return Submission{}, err
		}
		var eligible bool
		// Former staff stay out even if they registered before leaving the staff.
		err = tx.QueryRow(ctx, `SELECT clock_timestamp()>=c.ends_at OR contest_staff(c.id,$2)
   OR (EXISTS(SELECT 1 FROM contest_participants p WHERE p.contest_id=c.id AND p.owner_id=$2) AND contest_competitor(c,$2))
   FROM contests c WHERE c.id=$1`, contestID, owner).Scan(&eligible)
		if err != nil {
			return Submission{}, err
		}
		if !eligible {
			return Submission{}, ErrParticipationRequired
		}
	}
	// A sample check of an aggregate-mode problem carries acceptPoints instead of scoring, so that quitp is AC there
	// as in a scored run.
	result, err := scan(query(ctx, `WITH moment AS MATERIALIZED (SELECT clock_timestamp() AS now)
 INSERT INTO submissions
  (id,owner_id,problem_id,problem_version,problem_title,runtime,source,contest_id,created_at,job)
  SELECT $1,$2,id,selected_version,selected_draft->>'title',$6,$4,NULLIF($9,'')::uuid,moment.now,
  jsonb_build_object('privateDraft',($9='' AND NOT EXISTS(SELECT 1 FROM problem_drafts p WHERE p.id=$3 AND p.published_draft IS NOT NULL)),'image',$5::text,'easyTest',$8::boolean,'cases',selected_cases,`+judgeFields("selected_draft")+`)
  || CASE WHEN COALESCE(selected_draft->'scoring','null'::jsonb) = 'null'::jsonb THEN '{}'::jsonb
    WHEN NOT $8::boolean THEN jsonb_build_object('scoring',selected_draft->'scoring')
    WHEN selected_draft->'scoring'->>'mode' = 'aggregate' THEN jsonb_build_object('acceptPoints',true)
    ELSE '{}'::jsonb END
  FROM (
    SELECT id, COALESCE(published_draft,draft) AS selected_draft,
      CASE WHEN published_draft IS NULL THEN version ELSE published_version END AS selected_version
    FROM problem_drafts WHERE $9='' AND id=$3 AND (published_draft IS NOT NULL OR can_manage_problem(id,$2))
    UNION ALL
    SELECT cp.problem_id,cp.draft,cp.problem_version FROM contest_problems cp JOIN contests c ON c.id=cp.contest_id CROSS JOIN moment
    WHERE $9<>'' AND c.id=NULLIF($9,'')::uuid AND cp.problem_id=$3 AND
    (moment.now>=c.starts_at OR contest_problem_access(c.id,cp.problem_id,$2))
  ) problem CROSS JOIN moment
  CROSS JOIN LATERAL (
    SELECT COALESCE(jsonb_agg(c ORDER BY ordinal), '[]'::jsonb) AS selected_cases
    FROM jsonb_array_elements(COALESCE(selected_draft->'testCases','[]'::jsonb)) WITH ORDINALITY AS cases(c, ordinal)
    WHERE NOT $8::boolean OR c->'isSample' = 'true'::jsonb
  ) tests
  WHERE jsonb_array_length(selected_cases) > 0 AND jsonb_array_length(COALESCE(selected_draft->'testCases','[]'::jsonb)) > 0
  AND jsonb_array_length(COALESCE(selected_draft->'testCases','[]'::jsonb)) <= 100
  AND `+judgeReady("selected_draft", "$6", "$7::text[]", "$8::boolean")+`
  RETURNING `+columns, id, owner, problemID, source, image, runtime, checkerRuntimes, easyTest, contestID))
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotReady
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	return result, err
}

func (s *Store) Get(ctx context.Context, owner, id string) (Submission, error) {
	// Checker diagnostics can contain private tests and checker source.
	privateColumns := strings.Replace(columns, "result,", `CASE WHEN (COALESCE((job->>'easyTest')::boolean,false) AND ((job->'interactor' IS NOT NULL AND job->'interactor' <> 'null'::jsonb) OR (job->'runTwice' IS NOT NULL AND job->'runTwice' <> 'null'::jsonb))) OR EXISTS(SELECT 1 FROM problem_drafts p WHERE p.id=submissions.problem_id AND can_manage_problem(p.id,$2)) THEN result ELSE result-'checkerLog' END,`, 1)
	var hidden bool
	item, err := scan(s.Pool.QueryRow(ctx, `SELECT `+privateColumns+`,`+casesHidden("$2")+` FROM submissions WHERE id=$1 AND owner_id=$2`, id, owner), &hidden)
	if hidden {
		item.hideCases()
	}
	return item, err
}

// sent picks the submissions people sent: sample checks and the jobs that generate or validate tests are not
// submissions. The list of one's own submissions and the count of GET /stats draw the same line.
const sent = `NOT COALESCE((job->>'easyTest')::boolean,false) AND NOT COALESCE((job->>'generate')::boolean,false) AND NOT COALESCE((job->>'validate')::boolean,false)`

func (s *Store) List(ctx context.Context, owner string) ([]Submission, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+columns+` FROM submissions WHERE owner_id=$1 AND `+sent+` ORDER BY created_at DESC,id DESC LIMIT 50`, owner)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Submission, error) {
		item, err := scan(row)
		item.Source = ""
		if item.Result != nil {
			item.Result.CheckerLog = ""
		}
		return item, err
	})
}

// Count counts every submission people sent, to drafts and in running contests too.
func (s *Store) Count(ctx context.Context) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM submissions WHERE `+sent).Scan(&n)
	return n, err
}

func (s *Store) Claim(ctx context.Context) (Submission, Job, error) {
	// ponytail: one attempt; interrupted jobs become JE after the judge deadline. Add retry attempts for production.
	_, err := s.Pool.Exec(ctx, `UPDATE submissions SET status='DONE',finished_at=clock_timestamp(),result='{"verdict":"JE","passed":0,"total":0}' WHERE runtime IN `+localRuntimes+` AND status='RUNNING' AND started_at < clock_timestamp()-$1::int * interval '1 second'`, int((JudgeTimeout+time.Minute)/time.Second))
	if err != nil {
		return Submission{}, Job{}, err
	}
	var id string
	var raw []byte
	err = s.Pool.QueryRow(ctx, `UPDATE submissions SET status='RUNNING',started_at=clock_timestamp()
		WHERE id=(SELECT id FROM submissions WHERE runtime IN `+localRuntimes+` AND status='QUEUED' ORDER BY rejudged_at IS NOT NULL,COALESCE(rejudged_at,created_at),id FOR UPDATE SKIP LOCKED LIMIT 1)
		RETURNING id,job`).Scan(&id, &raw)
	if err != nil {
		return Submission{}, Job{}, err
	}
	item, err := scan(s.Pool.QueryRow(ctx, `SELECT `+columns+` FROM submissions WHERE id=$1`, id))
	var job Job
	if err == nil {
		err = json.Unmarshal(raw, &job)
		job.Runtime = item.Runtime
	}
	return item, job, err
}

// ResolveTestFiles replaces owner-visible file IDs with the immutable S3 locations used by the worker.
func (s *Store) ResolveTestFiles(ctx context.Context, job *Job) error {
	files := make(map[string][]*problems.TestFile)
	for i := range job.Cases {
		for _, file := range []*problems.TestFile{job.Cases[i].InputFile, job.Cases[i].OutputFile} {
			if file != nil {
				files[file.ID] = append(files[file.ID], file)
			}
		}
	}
	if len(files) == 0 {
		return nil
	}
	ids := make([]string, 0, len(files))
	for id := range files {
		ids = append(ids, id)
	}
	rows, err := s.Pool.Query(ctx, `SELECT id::text,object_key,version_id,sha256,size FROM test_files WHERE ready AND id::text=ANY($1::text[])`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, key, version, digest string
		var size int64
		if err = rows.Scan(&id, &key, &version, &digest, &size); err != nil {
			return err
		}
		for _, file := range files[id] {
			if file.Size != size || file.SHA256 != digest {
				return problems.ErrTestFile
			}
			file.Key, file.Version = key, version
		}
		delete(files, id)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if len(files) != 0 {
		return problems.ErrTestFile
	}
	return nil
}

type GenerationInput struct {
	RunInput
	ProblemVersion int64
	Job            Job
}

// CreateGeneration pins the version used by Service to construct the authorized cases.
func (s *Store) CreateGeneration(ctx context.Context, in GenerationInput) (Submission, error) {
	owner, id, problemID, source, runtime, job := in.Owner, in.ID, in.ProblemID, in.Source, in.Runtime, in.Job
	raw, err := json.Marshal(job)
	if err != nil {
		return Submission{}, err
	}
	tx, err := s.beginSubmission(ctx, owner, false, true)
	if err != nil {
		return Submission{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Lock the draft until insertion so a concurrent edit cannot change its version.
	var version int64
	if err = tx.QueryRow(ctx, `SELECT version FROM problem_drafts WHERE id=$1 AND can_manage_problem(id,$2) FOR SHARE`, problemID, owner).Scan(&version); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = problems.ErrNotFound
		}
		return Submission{}, err
	}
	if version != in.ProblemVersion {
		return Submission{}, problems.ErrConflict
	}
	result, err := scan(tx.QueryRow(ctx, `INSERT INTO submissions
 (id,owner_id,problem_id,problem_version,problem_title,runtime,source,job)
 SELECT $1,$2,id,version,draft->>'title',$5,$4,$6 FROM problem_drafts
 WHERE id=$3 AND can_manage_problem(id,$2) RETURNING `+columns, id, owner, problemID, source, runtime, raw))
	if err == nil {
		err = tx.Commit(ctx)
	}
	return result, err
}
