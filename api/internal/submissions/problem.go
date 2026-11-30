package submissions

import (
	"context"
	"github.com/jackc/pgx/v5"
)

// Scope narrows a problem's submission list: ScopeMine to the viewer's own submissions, ScopeTeam to those of the viewer
// and their current teammates in the contest (ADR 0024).
type Scope string

const (
	ScopeAll  Scope = ""
	ScopeMine Scope = "mine"
	ScopeTeam Scope = "team"
)

// submitterActive leaves out what a suspended account submitted. The array is evaluated once per query.
const submitterActive = ` AND submissions.owner_id<>ALL(ARRAY(SELECT s.owner_id FROM account_suspensions s WHERE s.lifted_at IS NULL))`

// Staff can review ordinary draft submissions from the contest problem page.
// Public views still hide draft runs, and contest submissions follow contestSubmissionVisible in their own contest
// (c.id), since $2 may be empty.
// The author and testers also review a featured problem's submissions before they unlock.
// Roles in the requested contest are subqueries so that they are checked once, not for every row.
// $4 is the Scope, and $6 keeps only the contest submissions of participants who are onsite now.
// The three conditions on job are the expressions of the submissions_job_flags statistics in
// 052_submission_list_indexes.sql, from which the planner tells how many runs they leave; change them together.
var problemSubmissionVisible = `problem_id=$1 AND ($2='' OR contest_id=NULLIF($2,'')::uuid OR
 (contest_id IS NULL AND (SELECT contest_staff(NULLIF($2,'')::uuid,$3))))
 AND NOT COALESCE((job->>'easyTest')::boolean,false)
 AND NOT COALESCE((job->>'generate')::boolean,false)
 AND NOT COALESCE((job->>'validate')::boolean,false)
 AND (($4<>'' AND owner_id=$3)
  OR ($4='team' AND contest_id=NULLIF($2,'')::uuid AND owner_id IN (SELECT unnest(contest_teammates(NULLIF($2,'')::uuid,$3))))
  OR ($4='' AND (
  (contest_id IS NULL AND EXISTS(SELECT 1 FROM problem_drafts p WHERE p.id=problem_id
   AND (can_manage_problem(p.id,$3) OR (SELECT contest_staff(NULLIF($2,'')::uuid,$3))
    OR (p.published_draft IS NOT NULL AND NOT COALESCE((submissions.job->>'privateDraft')::boolean,true)))))
  OR EXISTS(SELECT 1 FROM contests c WHERE c.id=contest_id AND ` + contestSubmissionVisible("c.id") + `)
 )))
 AND (NOT $6 OR (contest_id=NULLIF($2,'')::uuid AND submissions.owner_id IN (` + onsiteParticipants("NULLIF($2,'')::uuid") + `)))
 AND (owner_id=$3 OR can_manage_problem(problem_id,$3) OR COALESCE(featured_reveal_at(problem_id),'-infinity')<=statement_timestamp())` + submitterActive

func (s *Store) problemSubmissionsAccess(ctx context.Context, problemID, contestID, viewer string, scope Scope) error {
	var allowed bool
	var err error
	if contestID == "" {
		err = s.Pool.QueryRow(ctx, `SELECT published_draft IS NOT NULL OR can_manage_problem(id,$2) FROM problem_drafts WHERE id=$1`, problemID, viewer).Scan(&allowed)
	} else {
		// Before the start, staff list only the problems they can open, as in contestStaffSees.
		err = s.Pool.QueryRow(ctx, `SELECT c.ends_at<=statement_timestamp() OR ($4<>'' AND statement_timestamp()>=c.starts_at)
   OR (contest_staff(c.id,$3) AND (c.starts_at<=statement_timestamp() OR contest_problem_access(c.id,cp.problem_id,$3)))
   FROM contest_problems cp JOIN contests c ON c.id=cp.contest_id WHERE cp.problem_id=$1 AND c.id=$2`, problemID, contestID, viewer, string(scope)).Scan(&allowed)
	}
	if err != nil {
		return err
	}
	if !allowed || (scope != ScopeAll && viewer == "") {
		return pgx.ErrNoRows
	}
	return nil
}

// ProblemList lists a problem's submissions, in the contest when contestID is set. onsite keeps the contest submissions
// of participants who are onsite now. The conditions narrow and order the list inside what the viewer may see.
func (s *Store) ProblemList(ctx context.Context, problemID, contestID, viewer string, scope Scope, onsite bool, offset int, conditions ListConditions) (ContestSubmissionList, error) {
	if err := s.problemSubmissionsAccess(ctx, problemID, contestID, viewer, scope); err != nil {
		return ContestSubmissionList{}, err
	}
	query, args := problemListQuery(problemID, contestID, viewer, scope, onsite, offset, conditions)
	rows, err := s.Pool.Query(ctx, query, plannedPerCall(args)...)
	if err != nil {
		return ContestSubmissionList{}, err
	}
	return submissionList(rows, 50)
}

// problemListQuery gives ProblemList's page query and its arguments. The page is cut from the runs' id (listPage).
func problemListQuery(problemID, contestID, viewer string, scope Scope, onsite bool, offset int, conditions ListConditions) (string, []any) {
	// The visibility filter takes $1 to $6; the conditions follow it.
	narrow, extra := conditions.where(7)
	return listPage(`SELECT id FROM submissions WHERE `+problemSubmissionVisible+narrow+` ORDER BY `+conditions.order()+` LIMIT 51 OFFSET $5`, conditions),
		append([]any{problemID, contestID, viewer, string(scope), offset, onsite}, extra...)
}

func (s *Store) ProblemGet(ctx context.Context, problemID, id, viewer string) (Submission, error) {
	if err := s.problemSubmissionsAccess(ctx, problemID, "", viewer, ScopeAll); err != nil {
		return Submission{}, err
	}
	var shared, hidden bool
	item, err := scan(s.Pool.QueryRow(ctx, `SELECT `+columns+`,`+teammate+`,`+casesHidden("$3")+` FROM submissions WHERE `+problemSubmissionVisible+` AND id=$5`, problemID, "", viewer, string(ScopeAll), id, false), &shared, &hidden)
	return teamSubmission(item, shared, hidden), err
}

// Resolve a shared ID through the same visibility rules as the submission lists.
func (s *Store) VisibleGet(ctx context.Context, id, viewer string) (Submission, error) {
	var problemID, contestID string
	if err := s.Pool.QueryRow(ctx, `SELECT problem_id,COALESCE(contest_id::text,'') FROM submissions WHERE id=$1`, id).Scan(&problemID, &contestID); err != nil {
		return Submission{}, err
	}
	if contestID != "" {
		return s.ContestGet(ctx, contestID, id, viewer)
	}
	return s.ProblemGet(ctx, problemID, id, viewer)
}
