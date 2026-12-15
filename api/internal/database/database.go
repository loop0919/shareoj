// Package database manages the shared PostgreSQL pool and versioned migrations.
package database

import (
	"context"
	_ "embed"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// defaultPoolSize is the pool of a process that does not set DATABASE_MAX_CONNS (config.go).
const defaultPoolSize = 4

func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	return open(ctx, url, defaultPoolSize)
}

func open(ctx context.Context, url string, size int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("invalid DATABASE_URL")
	}
	cfg.MaxConns = size
	cfg.MinConns = 0
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, errors.New("cannot create database pool")
	}
	return pool, nil
}

//go:embed 001_problems.sql
var problemsSchema string

//go:embed 002_profiles.sql
var profilesSchema string

//go:embed 003_publications.sql
var publicationsSchema string

//go:embed 004_submissions.sql
var submissionsSchema string

//go:embed 005_judge_outbox.sql
var judgeOutboxSchema string

//go:embed 006_test_files.sql
var testFilesSchema string

//go:embed 007_multilanguage_dispatch.sql
var multilanguageDispatchSchema string

//go:embed 008_judge_progress.sql
var judgeProgressSchema string

//go:embed 009_generated_test_files.sql
var generatedTestFilesSchema string

//go:embed 010_problem_favorites.sql
var problemFavoritesSchema string

//go:embed 011_sample_case_flags.sql
var sampleCaseFlagsSchema string

//go:embed 012_contests.sql
var contestsSchema string

//go:embed 013_problem_submissions.sql
var problemSubmissionsSchema string

//go:embed 014_tester_invitations.sql
var testerInvitationsSchema string

//go:embed 015_profile_accounts.sql
var profileAccountsSchema string

//go:embed 016_notifications.sql
var notificationsSchema string

//go:embed 017_content_images.sql
var contentImagesSchema string

//go:embed 018_difficulty_votes.sql
var difficultyVotesSchema string

//go:embed 019_reserved.sql
var reservedSchema string

//go:embed 020_contest_participants.sql
var contestParticipantsSchema string

//go:embed 021_featured_problems.sql
var featuredProblemsSchema string

//go:embed 022_featured_previews.sql
var featuredPreviewsSchema string

//go:embed 023_creation_quotas.sql
var creationQuotasSchema string

//go:embed 024_registration_quotas.sql
var registrationQuotasSchema string

//go:embed 025_contest_drafts.sql
var contestDraftsSchema string

//go:embed 026_account_deletion.sql
var accountDeletionSchema string

//go:embed 027_user_editorials.sql
var userEditorialsSchema string

//go:embed 028_tags.sql
var tagsSchema string

//go:embed 029_scheduled_problems.sql
var scheduledProblemsSchema string

//go:embed 030_rejudges.sql
var rejudgesSchema string

//go:embed 031_contest_roles.sql
var contestRolesSchema string

//go:embed 032_contest_setters.sql
var contestSettersSchema string

//go:embed 033_contest_setter_draft_guard.sql
var contestSetterDraftGuardSchema string

//go:embed 034_contest_freeze.sql
var contestFreezeSchema string

//go:embed 035_contest_teams.sql
var contestTeamsSchema string

//go:embed 036_contest_team_visibility.sql
var contestTeamVisibilitySchema string

//go:embed 037_contest_onsite_kept_open.sql
var contestOnsiteKeptOpenSchema string

//go:embed 038_contest_team_individuals.sql
var contestTeamIndividualsSchema string

//go:embed 039_contest_onsite_drop_kept_open.sql
var contestOnsiteDropKeptOpenSchema string

//go:embed 040_submission_full_score.sql
var submissionFullScoreSchema string

//go:embed 041_contest_clarifications.sql
var contestClarificationsSchema string

//go:embed 042_contest_notifications.sql
var contestNotificationsSchema string

//go:embed 043_rejudge_notifications.sql
var rejudgeNotificationsSchema string

//go:embed 044_contest_announcements.sql
var contestAnnouncementsSchema string

//go:embed 045_clarification_setters.sql
var clarificationSettersSchema string

//go:embed 046_code_runs.sql
var codeRunsSchema string

//go:embed 047_featured_starts_at_22.sql
var featuredStartsAt22Schema string

//go:embed 048_content_folders.sql
var contentFoldersSchema string

//go:embed 049_post_created_at.sql
var postCreatedAtSchema string

//go:embed 050_solver_indexes.sql
var solverIndexesSchema string

//go:embed 051_submission_list_conditions.sql
var submissionListConditionsSchema string

//go:embed 052_submission_list_indexes.sql
var submissionListIndexesSchema string

//go:embed 053_account_suspensions.sql
var accountSuspensionsSchema string

//go:embed 054_judge_pool_status.sql
var judgePoolStatusSchema string

//go:embed 055_contest_capacity_plans.sql
var contestCapacityPlansSchema string

//go:embed 056_runtime_replacement.sql
var runtimeReplacementSchema string

//go:embed 057_profile_statistics.sql
var profileStatisticsSchema string

//go:embed 058_partial_ac.sql
var partialACSchema string

//go:embed 059_submission_score_indexes.sql
var submissionScoreIndexesSchema string

// migrations lists the schemas in version order: version N is the Nth entry, from NNN_*.sql.
// Add a migration at the end under the next number. Deployed databases record the versions they applied, so never
// remove or reorder an entry; a reverted migration keeps its number reserved, like 019_reserved.sql.
func migrations() []string {
	return []string{
		problemsSchema,
		profilesSchema,
		publicationsSchema,
		submissionsSchema,
		judgeOutboxSchema,
		testFilesSchema,
		multilanguageDispatchSchema,
		judgeProgressSchema,
		generatedTestFilesSchema,
		problemFavoritesSchema,
		sampleCaseFlagsSchema,
		contestsSchema,
		problemSubmissionsSchema,
		testerInvitationsSchema,
		profileAccountsSchema,
		notificationsSchema,
		contentImagesSchema,
		difficultyVotesSchema,
		reservedSchema,
		contestParticipantsSchema,
		featuredProblemsSchema,
		featuredPreviewsSchema,
		creationQuotasSchema,
		registrationQuotasSchema,
		contestDraftsSchema,
		accountDeletionSchema,
		userEditorialsSchema,
		tagsSchema,
		scheduledProblemsSchema,
		rejudgesSchema,
		contestRolesSchema,
		contestSettersSchema,
		contestSetterDraftGuardSchema,
		contestFreezeSchema,
		contestTeamsSchema,
		contestTeamVisibilitySchema,
		contestOnsiteKeptOpenSchema,
		contestTeamIndividualsSchema,
		contestOnsiteDropKeptOpenSchema,
		submissionFullScoreSchema,
		contestClarificationsSchema,
		contestNotificationsSchema,
		rejudgeNotificationsSchema,
		contestAnnouncementsSchema,
		clarificationSettersSchema,
		codeRunsSchema,
		featuredStartsAt22Schema,
		contentFoldersSchema,
		postCreatedAtSchema,
		solverIndexesSchema,
		submissionListConditionsSchema,
		submissionListIndexesSchema,
		accountSuspensionsSchema,
		judgePoolStatusSchema,
		contestCapacityPlansSchema,
		runtimeReplacementSchema,
		profileStatisticsSchema,
		partialACSchema,
		submissionScoreIndexesSchema,
	}
}

func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(709091001)`); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version bigint PRIMARY KEY)`); err != nil {
		return err
	}
	for index, schema := range migrations() {
		version := index + 1
		var applied bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version=$1)`, version).Scan(&applied); err != nil {
			return err
		}
		if applied {
			continue
		}
		if _, err = tx.Exec(ctx, schema); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO schema_migrations VALUES ($1)`, version); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
