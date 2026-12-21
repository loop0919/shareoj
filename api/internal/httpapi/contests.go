package httpapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"

	"judge/api/internal/contests"
	"judge/api/internal/problems"
	"judge/api/internal/submissions"
)

// anonymous serves a contest route to a viewer who is not signed in.
func anonymous(next actorHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { next(w, r, "") }
}

// available keeps contest responses out of caches and refuses them without a database.
func (p contestHandler) available(w http.ResponseWriter) bool {
	w.Header().Set("Cache-Control", "no-store")
	if p.Contests == nil {
		authError(w, 503, "database_unavailable")
		return false
	}
	return true
}

// contestID returns the route's contest id once the contest store is available; notFound is the route's code for an
// id that cannot exist. A hidden contest is gone for everyone, its setters included, so its id gets the same answer.
func (p contestHandler) contestID(w http.ResponseWriter, r *http.Request, notFound string) (string, bool) {
	if !p.available(w) {
		return "", false
	}
	id := r.PathValue("id")
	if !problemID.MatchString(id) {
		authError(w, 404, notFound)
		return "", false
	}
	hidden, err := p.Contests.Hidden(r.Context(), id)
	if err != nil {
		contestError(w, err)
		return "", false
	}
	if hidden {
		authError(w, 404, notFound)
		return "", false
	}
	return id, true
}

// judging refuses the submission routes without a submission store.
func (p contestHandler) judging(w http.ResponseWriter) bool {
	if p.Submissions == nil {
		authError(w, 503, "judging_unavailable")
		return false
	}
	return true
}

func (p contestHandler) judgePolicy() contests.JudgePolicy {
	return contests.JudgePolicy{KnownRuntimes: submissions.RuntimeIDs(), EnabledRuntimes: p.Judging.RuntimeIDs()}
}

func (p contestHandler) contestList(w http.ResponseWriter, r *http.Request, owner string) {
	if !p.available(w) {
		return
	}
	offset, ok := pageOffset(w, r)
	if !ok {
		return
	}
	list, err := p.Contests.List(r.Context(), owner, offset)
	if err != nil {
		contestError(w, err)
		return
	}
	more := len(list) > 50
	if more {
		list = list[:50]
	}
	writeAuthJSON(w, 200, offsetResponse[contests.Contest]{Items: list, HasMore: more})
}

func (p contestHandler) contestSchedule(w http.ResponseWriter, r *http.Request, owner string) {
	if !p.available(w) {
		return
	}
	items, err := p.Contests.ParticipationSchedule(r.Context(), owner)
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, map[string]any{"items": items})
}

func (p contestHandler) upcomingContests(w http.ResponseWriter, r *http.Request, _ string) {
	p.scheduledContests(w, r, p.Contests.UpcomingContests)
}

func (p contestHandler) runningContests(w http.ResponseWriter, r *http.Request, _ string) {
	p.scheduledContests(w, r, p.Contests.RunningContests)
}

func (p contestHandler) scheduledContests(w http.ResponseWriter, r *http.Request, list func(context.Context) ([]contests.ScheduledContest, error)) {
	if !p.available(w) {
		return
	}
	items, err := list(r.Context())
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, itemsResponse[contests.ScheduledContest]{Items: items})
}

func (p contestHandler) contestDetail(w http.ResponseWriter, r *http.Request, owner string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	result, err := p.get(r, id, owner)
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func (p contestHandler) saveContest(w http.ResponseWriter, r *http.Request, owner string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	var in contests.Input
	if !contentJSON(w, r, &in) {
		return
	}
	if in.PenaltyMinutes == nil {
		value := 5
		in.PenaltyMinutes = &value
	}
	if !contests.ValidInput(in) {
		authError(w, 400, "invalid_contest")
		return
	}
	var result contests.Contest
	err := p.Contests.Save(r.Context(), owner, id, in, p.judgePolicy())
	if err == nil {
		result, err = p.Contests.Get(r.Context(), id, owner)
	}
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func (p contestHandler) joinContest(w http.ResponseWriter, r *http.Request, owner string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	var in contests.JoinInput
	if !optionalJSON(w, r, &in) {
		return
	}
	if err := contests.ValidJoin(in); err != nil {
		joinInputError(w, err)
		return
	}
	var result contests.Contest
	err := p.Contests.Join(r.Context(), id, owner, in)
	if err == nil {
		result, err = p.get(r, id, owner)
	}
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

// leaveContest cancels the actor's registration and answers with the contest as they see it then, as joinContest does.
func (p contestHandler) leaveContest(w http.ResponseWriter, r *http.Request, owner string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	var result contests.Contest
	err := p.Contests.Leave(r.Context(), id, owner)
	if err == nil {
		result, err = p.get(r, id, owner)
	}
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func (p contestHandler) revealContest(w http.ResponseWriter, r *http.Request, owner string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	var result contests.Contest
	err := p.Contests.Reveal(r.Context(), id, owner, p.Operators[owner])
	if err == nil {
		result, err = p.get(r, id, owner)
	}
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func (p contestHandler) contestProblem(w http.ResponseWriter, r *http.Request, owner string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	pid := r.PathValue("problem")
	if !problemID.MatchString(pid) {
		authError(w, 404, "problem_not_found")
		return
	}
	result, err := p.Contests.Problem(r.Context(), id, pid, owner)
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func (p contestHandler) contestProblemSubmissions(w http.ResponseWriter, r *http.Request, owner string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok || !p.judging(w) {
		return
	}
	offset, ok := pageOffset(w, r)
	if !ok {
		return
	}
	pid := r.PathValue("problem")
	if !problemID.MatchString(pid) {
		authError(w, 404, "problem_not_found")
		return
	}
	scope, ok := submissionScope(w, r, owner, true)
	if !ok {
		return
	}
	onsite, ok := onsiteScope(w, r)
	if !ok {
		return
	}
	conditions, ok := listConditions(w, r)
	if !ok {
		return
	}
	// The viewer's own or team's list ignores the onsite filter.
	result, err := p.Submissions.ProblemList(r.Context(), pid, id, owner, scope, onsite && scope == submissions.ScopeAll, offset, conditions)
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func (p contestHandler) contestStandings(w http.ResponseWriter, r *http.Request, owner string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	onsite, ok := onsiteScope(w, r)
	if !ok {
		return
	}
	// The public route always serves the frozen table; staff ask for the live one through /my (ADR 0023).
	result, err := p.Contests.Standings(r.Context(), id, owner, owner != "" && r.URL.Query().Get("live") == "1", onsite)
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func (p contestHandler) contestWatch(w http.ResponseWriter, r *http.Request, owner string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	onsite, ok := onsiteScope(w, r)
	if !ok {
		return
	}
	result, err := p.Contests.Watch(r.Context(), id, owner, onsite)
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func (p contestHandler) contestSubmissions(w http.ResponseWriter, r *http.Request, owner string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok || !p.judging(w) {
		return
	}
	offset, ok := pageOffset(w, r)
	if !ok {
		return
	}
	limit, ok := pageLimit(w, r)
	if !ok {
		return
	}
	scope, ok := submissionScope(w, r, owner, true)
	if !ok {
		return
	}
	onsite, ok := onsiteScope(w, r)
	if !ok {
		return
	}
	problem := r.URL.Query().Get("problem")
	if problem != "" && !problemID.MatchString(problem) {
		authError(w, 400, "invalid_request")
		return
	}
	conditions, ok := listConditions(w, r)
	if !ok {
		return
	}
	result, err := p.Submissions.ContestList(r.Context(), id, owner, scope, offset, limit, onsite, problem, conditions)
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func (p contestHandler) contestSubmission(w http.ResponseWriter, r *http.Request, owner string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok || !p.judging(w) {
		return
	}
	sid := r.PathValue("submission")
	if !problemID.MatchString(sid) {
		authError(w, 404, "submission_not_found")
		return
	}
	result, err := p.Submissions.ContestGet(r.Context(), id, sid, owner)
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

// get adds what only the handler knows: operators may also reveal results.
func (p contestHandler) get(r *http.Request, id, viewer string) (contests.Contest, error) {
	c, err := p.Contests.Get(r.Context(), id, viewer)
	if err == nil && p.Operators[viewer] && c.Revealable() {
		c.CanRevealResults = true
	}
	return c, err
}

// The draft routes serve unpublished contests. They live in their own table, so contest routes never see them.
func (p contestHandler) contestDrafts(w http.ResponseWriter, r *http.Request, owner string) {
	if !p.available(w) {
		return
	}
	offset, ok := pageOffset(w, r)
	if !ok {
		return
	}
	list, err := p.Contests.Drafts(r.Context(), owner, offset)
	if err != nil {
		contestError(w, err)
		return
	}
	more := len(list) > 50
	if more {
		list = list[:50]
	}
	writeAuthJSON(w, 200, offsetResponse[contests.DraftSummary]{Items: list, HasMore: more})
}

func (p contestHandler) contestDraft(w http.ResponseWriter, r *http.Request, owner string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	result, err := p.Contests.Draft(r.Context(), owner, id, p.judgePolicy())
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func (p contestHandler) saveContestDraft(w http.ResponseWriter, r *http.Request, owner string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	var in contests.DraftInput
	if !contentJSON(w, r, &in) {
		return
	}
	if !contests.ValidDraft(in) {
		authError(w, 400, "invalid_contest")
		return
	}
	result, err := p.Contests.SaveDraft(r.Context(), owner, id, in, p.judgePolicy())
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func (p contestHandler) deleteContestDraft(w http.ResponseWriter, r *http.Request, owner string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	version, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
	if err != nil || version <= 0 {
		authError(w, 400, "invalid_version")
		return
	}
	if err = p.Contests.DeleteDraft(r.Context(), owner, id, version); err != nil {
		contestError(w, err)
		return
	}
	w.WriteHeader(204)
}

func (p contestHandler) publishContestDraft(w http.ResponseWriter, r *http.Request, owner string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	var in struct {
		Version int64 `json:"version"`
	}
	if !contentJSON(w, r, &in) {
		return
	}
	if in.Version <= 0 || in.Version > 9007199254740990 {
		authError(w, 400, "invalid_version")
		return
	}
	var result contests.Contest
	err := p.Contests.Publish(r.Context(), owner, id, in.Version, p.judgePolicy())
	if err == nil {
		result, err = p.Contests.Get(r.Context(), id, owner)
	}
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

// setterInvitation serves co-setter links. A setter's POST returns the contest's link, creating it on first use, and
// PUT replaces it. With a token, GET previews the invitation and POST joins it.
func (p contestHandler) setterInvitation(w http.ResponseWriter, r *http.Request, actor string) {
	if p.Contests == nil {
		authError(w, 503, "database_unavailable")
		return
	}
	var result any
	var err error
	if token := r.PathValue("token"); token != "" {
		if !testerToken.MatchString(token) {
			authError(w, 404, "contest_not_found")
			return
		}
		result, err = p.Contests.SetterInvitation(r.Context(), actor, token, r.Method == http.MethodPost)
	} else {
		id := r.PathValue("id")
		if !problemID.MatchString(id) {
			authError(w, 404, "contest_not_found")
			return
		}
		var token string
		token, err = p.Contests.SetterInvitationLink(r.Context(), actor, id, r.Method == http.MethodPut)
		result = map[string]string{"token": token}
	}
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

// setter removes a co-setter: the owner removes anyone, and a co-setter removes themselves to leave.
func (p contestHandler) setter(w http.ResponseWriter, r *http.Request, actor string) {
	if p.Contests == nil {
		authError(w, 503, "database_unavailable")
		return
	}
	id, handle := r.PathValue("id"), r.PathValue("handle")
	if !problemID.MatchString(id) || !userHandle.MatchString(handle) {
		authError(w, 404, "setter_not_found")
		return
	}
	if err := p.Contests.RemoveSetter(r.Context(), actor, id, handle); err != nil {
		contestError(w, err)
		return
	}
	w.WriteHeader(204)
}

// optionalJSON reads a JSON body that may be empty. Clients from before the participation body send none (ADR 0024).
func optionalJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<10))
	var large *http.MaxBytesError
	switch {
	case errors.As(err, &large):
		authError(w, 413, "request_too_large")
		return false
	case err != nil:
		authError(w, 400, "invalid_request")
		return false
	case len(bytes.TrimSpace(data)) == 0:
		return true
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	return contentJSON(w, r, target)
}

func joinInputError(w http.ResponseWriter, err error) {
	if errors.Is(err, contests.ErrInvalidTeamName) {
		authError(w, 400, "invalid_team_name")
		return
	}
	authError(w, 400, "invalid_request")
}

// The team routes serve the viewer's own team: its join code, a new code, a new name, and leaving or removing a
// member.
func (p contestHandler) myTeam(w http.ResponseWriter, r *http.Request, actor string) {
	id, ok := p.contestID(w, r, "team_not_found")
	if !ok {
		return
	}
	result, err := p.Contests.MyTeam(r.Context(), id, actor)
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func (p contestHandler) renewTeamCode(w http.ResponseWriter, r *http.Request, actor string) {
	id, ok := p.contestID(w, r, "team_not_found")
	if !ok {
		return
	}
	result, err := p.Contests.RenewTeamCode(r.Context(), id, actor)
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func (p contestHandler) renameTeam(w http.ResponseWriter, r *http.Request, actor string) {
	id, ok := p.contestID(w, r, "team_not_found")
	if !ok {
		return
	}
	name, ok := teamName(w, r)
	if !ok {
		return
	}
	result, err := p.Contests.RenameTeam(r.Context(), id, actor, name)
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func (p contestHandler) removeTeamMember(w http.ResponseWriter, r *http.Request, actor string) {
	id, ok := p.contestID(w, r, "team_not_found")
	if !ok {
		return
	}
	handle := r.PathValue("handle")
	if !userHandle.MatchString(handle) {
		authError(w, 404, "team_member_not_found")
		return
	}
	if err := p.Contests.RemoveTeamMember(r.Context(), id, actor, handle); err != nil {
		contestError(w, err)
		return
	}
	w.WriteHeader(204)
}

func teamName(w http.ResponseWriter, r *http.Request) (string, bool) {
	var in struct {
		Name string `json:"name"`
	}
	if !contentJSON(w, r, &in) {
		return "", false
	}
	if !contests.ValidTeamName(in.Name) {
		authError(w, 400, "invalid_team_name")
		return "", false
	}
	return in.Name, true
}

// venue shows setters the onsite division and its passphrase, and replaces the passphrase until the end.
func (p contestHandler) venue(w http.ResponseWriter, r *http.Request, actor string) {
	if p.Contests == nil {
		authError(w, 503, "database_unavailable")
		return
	}
	id := r.PathValue("id")
	if !problemID.MatchString(id) {
		authError(w, 404, "contest_not_found")
		return
	}
	var result contests.Venue
	var err error
	if r.Method == http.MethodPut {
		var in struct {
			Passphrase string `json:"passphrase"`
		}
		if !contentJSON(w, r, &in) {
			return
		}
		if !contests.ValidPassphrase(in.Passphrase) {
			authError(w, 400, "invalid_venue_passphrase")
			return
		}
		result, err = p.Contests.RotatePassphrase(r.Context(), id, actor, in.Passphrase)
	} else {
		result, err = p.Contests.Venue(r.Context(), id, actor)
	}
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

// The entrant routes serve the setters' participant list and their changes: making a participant or a team onsite,
// and a team's name.
func (p contestHandler) entrants(w http.ResponseWriter, r *http.Request, actor string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	list, err := p.Contests.Entrants(r.Context(), id, actor)
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, itemsResponse[contests.Entrant]{Items: list})
}

func (p contestHandler) setParticipantOnsite(w http.ResponseWriter, r *http.Request, actor string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	handle := r.PathValue("handle")
	if !userHandle.MatchString(handle) {
		authError(w, 404, "participant_not_found")
		return
	}
	p.setOnsite(w, r, id, actor, handle, "")
}

func (p contestHandler) setTeamOnsite(w http.ResponseWriter, r *http.Request, actor string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	team := r.PathValue("team")
	if !problemID.MatchString(team) {
		authError(w, 404, "team_not_found")
		return
	}
	p.setOnsite(w, r, id, actor, "", team)
}

// setOnsite makes a participant (by handle) or a team onsite or not.
func (p contestHandler) setOnsite(w http.ResponseWriter, r *http.Request, id, actor, handle, team string) {
	var in struct {
		Onsite *bool `json:"onsite"`
	}
	if !contentJSON(w, r, &in) {
		return
	}
	if in.Onsite == nil {
		authError(w, 400, "invalid_request")
		return
	}
	result, err := p.Contests.SetOnsite(r.Context(), id, actor, handle, team, *in.Onsite)
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func (p contestHandler) renameEntrantTeam(w http.ResponseWriter, r *http.Request, actor string) {
	id, ok := p.contestID(w, r, "contest_not_found")
	if !ok {
		return
	}
	team := r.PathValue("team")
	if !problemID.MatchString(team) {
		authError(w, 404, "team_not_found")
		return
	}
	name, ok := teamName(w, r)
	if !ok {
		return
	}
	result, err := p.Contests.RenameEntrantTeam(r.Context(), id, actor, team, name)
	if err != nil {
		contestError(w, err)
		return
	}
	writeAuthJSON(w, 200, result)
}

func contestError(w http.ResponseWriter, err error) {
	var attempts *contests.AttemptsError
	switch {
	case creationQuotaError(w, err):
	case errors.As(err, &attempts):
		w.Header().Set("Retry-After", strconv.Itoa(attempts.RetryAfter))
		authError(w, 429, "contest_attempts_limited")
	case errors.Is(err, pgx.ErrNoRows):
		authError(w, 404, "contest_not_found")
	case errors.Is(err, contests.ErrClarificationUnavailable):
		authError(w, 409, "clarification_unavailable")
	case errors.Is(err, contests.ErrClarificationConflict):
		authError(w, 409, "clarification_conflict")
	case errors.Is(err, contests.ErrParticipationUnavailable):
		authError(w, 409, "contest_participation_unavailable")
	case errors.Is(err, contests.ErrParticipationLocked):
		authError(w, 409, "contest_participation_locked")
	case errors.Is(err, contests.ErrSetterNotFound):
		authError(w, 404, "setter_not_found")
	case errors.Is(err, contests.ErrInvitationClosed):
		authError(w, 409, "contest_invitation_closed")
	case errors.Is(err, problems.ErrParticipantLocked):
		authError(w, 409, "contest_participant_locked")
	case errors.Is(err, contests.ErrParticipantProblem):
		authError(w, 409, "contest_participant_problem")
	case errors.Is(err, contests.ErrResultsPending):
		authError(w, 409, "contest_results_pending")
	case errors.Is(err, contests.ErrTeamUnavailable):
		authError(w, 409, "contest_team_unavailable")
	case errors.Is(err, contests.ErrIndividualLocked):
		authError(w, 409, "contest_individual_locked")
	case errors.Is(err, contests.ErrOnsiteUnavailable):
		authError(w, 409, "contest_onsite_unavailable")
	case errors.Is(err, contests.ErrOnsiteIrreversible):
		authError(w, 400, "onsite_irreversible")
	case errors.Is(err, contests.ErrIncorrectTeamCode):
		authError(w, 400, "incorrect_team_code")
	case errors.Is(err, contests.ErrIncorrectPassphrase):
		authError(w, 400, "incorrect_venue_passphrase")
	case errors.Is(err, contests.ErrTeamFull):
		authError(w, 409, "team_full")
	case errors.Is(err, contests.ErrTeamNameTaken):
		authError(w, 409, "team_name_taken")
	case errors.Is(err, contests.ErrAlreadyInTeam):
		authError(w, 409, "team_already_joined")
	case errors.Is(err, contests.ErrTeamLocked):
		authError(w, 409, "team_locked")
	case errors.Is(err, contests.ErrTeamNotFound):
		authError(w, 404, "team_not_found")
	case errors.Is(err, contests.ErrTeamMemberNotFound):
		authError(w, 404, "team_member_not_found")
	case errors.Is(err, contests.ErrParticipantNotFound):
		authError(w, 404, "participant_not_found")
	case errors.Is(err, contests.ErrTeamModeLocked):
		authError(w, 409, "contest_team_mode_locked")
	case errors.Is(err, contests.ErrTeamSizeLocked):
		authError(w, 409, "contest_team_size_locked")
	case errors.Is(err, contests.ErrNotReady):
		authError(w, 409, "contest_not_ready")
	case errors.Is(err, contests.ErrConflict):
		authError(w, 409, "contest_conflict")
	case errors.Is(err, contests.ErrPointsRequired):
		authError(w, 400, "invalid_contest")
	default:
		authError(w, 503, "database_unavailable")
	}
}
