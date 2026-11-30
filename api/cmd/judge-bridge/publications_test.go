package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"judge/api/internal/moderation"
)

type fakeAlerter struct {
	sent []string
	err  error
}

func (f *fakeAlerter) Alert(_ context.Context, content string) error {
	f.sent = append(f.sent, content)
	return f.err
}

// Made-up thresholds for the tests.
var testBursts = moderation.BurstConfig{AccountCount: 3, AccountWindow: 10 * time.Minute, SiteCount: 6, SiteWindow: time.Hour}

const (
	scheduleEvent = `{"source":"aws.events","detail-type":"Scheduled Event"}`
	siteURL       = "https://example.com"
)

// seedBurst publishes three problems of one account a minute ago.
func seedBurst(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	if _, err := db.Exec(ctx, `INSERT INTO user_profiles(owner_id,handle) VALUES('alice','alice')`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", 200000+i)
		if _, err := db.Exec(ctx, `INSERT INTO problem_drafts(id,owner_id,draft,published_draft,published_version,published_at) VALUES($1,'alice','{"title":"t"}','{"title":"problem"}'::jsonb,1,now()-interval '1 minute')`, id); err != nil {
			t.Fatal(err)
		}
	}
}

func burstBridge(db *pgxpool.Pool, alerts alerter, cfg moderation.BurstConfig) bridge {
	return bridge{db: db, alerts: alerts, bursts: cfg, siteURL: siteURL}
}

func TestWatchPublicationsSendsOnSchedule(t *testing.T) {
	db := migratedDB(t)
	seedBurst(t, db)
	alerts := &fakeAlerter{}
	b := burstBridge(db, alerts, testBursts)
	if _, err := b.handle(context.Background(), json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if len(alerts.sent) != 0 {
		t.Fatalf("a wake-up sent %v", alerts.sent)
	}
	if _, err := b.handle(context.Background(), json.RawMessage(scheduleEvent)); err != nil {
		t.Fatal(err)
	}
	if len(alerts.sent) != 1 || !strings.HasPrefix(alerts.sent[0], "公開の急増\nユーザーID: `alice`") {
		t.Fatalf("sent %q", alerts.sent)
	}
	// The same burst is not reported twice within the cooldown.
	if _, err := b.handle(context.Background(), json.RawMessage(scheduleEvent)); err != nil {
		t.Fatal(err)
	}
	if len(alerts.sent) != 1 {
		t.Fatalf("reported again: %q", alerts.sent)
	}
}

func TestWatchPublicationsMessageMatchesBurst(t *testing.T) {
	db := migratedDB(t)
	seedBurst(t, db)
	// Read the expected text from an identical database state through the same store.
	want, err := (&moderation.Store{Pool: db}).Bursts(context.Background(), testBursts)
	if err != nil || len(want) != 1 {
		t.Fatalf("bursts %v %v", want, err)
	}
	if _, err := db.Exec(context.Background(), `DELETE FROM publication_alerts`); err != nil {
		t.Fatal(err)
	}
	alerts := &fakeAlerter{}
	if _, err := burstBridge(db, alerts, testBursts).handle(context.Background(), json.RawMessage(scheduleEvent)); err != nil {
		t.Fatal(err)
	}
	if len(alerts.sent) != 1 || alerts.sent[0] != want[0].Message(siteURL) {
		t.Fatalf("sent %q want %q", alerts.sent, want[0].Message(siteURL))
	}
}

func TestWatchPublicationsDisabled(t *testing.T) {
	db := migratedDB(t)
	seedBurst(t, db)
	for name, b := range map[string]bridge{
		"no function": burstBridge(db, nil, testBursts),
		"zero config": burstBridge(db, &fakeAlerter{}, moderation.BurstConfig{}),
	} {
		if _, err := b.handle(context.Background(), json.RawMessage(scheduleEvent)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if a, ok := b.alerts.(*fakeAlerter); ok && len(a.sent) != 0 {
			t.Fatalf("%s sent %v", name, a.sent)
		}
	}
	var n int
	if err := db.QueryRow(context.Background(), `SELECT COUNT(*) FROM publication_alerts`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("recorded %d alerts (%v)", n, err)
	}
}

func TestWatchPublicationsFailureIsOnlyLogged(t *testing.T) {
	db := migratedDB(t)
	seedBurst(t, db)
	logs := captureLogs(t)
	alerts := &fakeAlerter{err: errors.New("lambda unavailable")}
	if _, err := burstBridge(db, alerts, testBursts).handle(context.Background(), json.RawMessage(scheduleEvent)); err != nil {
		t.Fatalf("handle failed: %v", err)
	}
	var failed bool
	for _, event := range logEvents(t, logs) {
		switch event["event"] {
		case "publication_watch_failed":
			failed = true
		case "failure":
			t.Fatalf("platform failure logged: %v", event)
		}
	}
	if !failed {
		t.Fatalf("no publication_watch_failed in %s", logs)
	}
	if strings.Contains(logs.String(), "alice") || strings.Contains(logs.String(), "公開の急増") {
		t.Fatalf("message content logged: %s", logs)
	}
}

// failedStages are the stages of the publication_watch_failed events logged, and fails on a platform failure.
func failedStages(t *testing.T, logs *bytes.Buffer) []string {
	t.Helper()
	var stages []string
	for _, event := range logEvents(t, logs) {
		switch event["event"] {
		case "publication_watch_failed":
			stages = append(stages, fmt.Sprint(event["stage"]))
		case "failure":
			t.Fatalf("platform failure logged: %v", event)
		}
	}
	return stages
}

// A burst whose message could not be sent is sent by the next run.
func TestWatchPublicationsSendsAgainAfterFailure(t *testing.T) {
	db := migratedDB(t)
	seedBurst(t, db)
	logs := captureLogs(t)
	failing := &fakeAlerter{err: errors.New("lambda unavailable")}
	if _, err := burstBridge(db, failing, testBursts).handle(context.Background(), json.RawMessage(scheduleEvent)); err != nil {
		t.Fatal(err)
	}
	if stages := failedStages(t, logs); len(failing.sent) != 1 || !slices.Equal(stages, []string{"alert"}) {
		t.Fatalf("sent %q, failures %v", failing.sent, stages)
	}
	alerts := &fakeAlerter{}
	b := burstBridge(db, alerts, testBursts)
	for range 2 {
		if _, err := b.handle(context.Background(), json.RawMessage(scheduleEvent)); err != nil {
			t.Fatal(err)
		}
	}
	if len(alerts.sent) != 1 || alerts.sent[0] != failing.sent[0] {
		t.Fatalf("sent %q, want once %q", alerts.sent, failing.sent[0])
	}
}

// A burst that can be neither sent nor unmarked is logged at both stages.
func TestWatchPublicationsUnmarkFailure(t *testing.T) {
	db := migratedDB(t)
	seedBurst(t, db)
	for _, statement := range []string{
		`CREATE FUNCTION keep_alerts() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'kept'; END $$`,
		`CREATE TRIGGER keep_alerts BEFORE DELETE ON publication_alerts FOR EACH ROW EXECUTE FUNCTION keep_alerts()`,
	} {
		if _, err := db.Exec(context.Background(), statement); err != nil {
			t.Fatal(err)
		}
	}
	logs := captureLogs(t)
	if _, err := burstBridge(db, &fakeAlerter{err: errors.New("lambda unavailable")}, testBursts).handle(context.Background(), json.RawMessage(scheduleEvent)); err != nil {
		t.Fatal(err)
	}
	if stages := failedStages(t, logs); !slices.Equal(stages, []string{"alert", "unmark"}) {
		t.Fatalf("failures %v", stages)
	}
}

// When recording the site's burst fails, the accounts' bursts recorded before it are still sent.
func TestWatchPublicationsSendsWhatWasRecorded(t *testing.T) {
	db := migratedDB(t)
	seedBurst(t, db)
	for _, statement := range []string{
		`INSERT INTO user_profiles(owner_id,handle) VALUES('bob','bob')`,
		`INSERT INTO blog_posts(id,owner_id,title,markdown,published_title,published_markdown,published_version,published_at)
 SELECT gen_random_uuid(),'bob','d','d','post','body',1,now()-interval '1 minute' FROM generate_series(1,3)`,
		`CREATE FUNCTION refuse_site() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN IF NEW.subject='site' THEN RAISE EXCEPTION 'refused'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER refuse_site BEFORE INSERT OR UPDATE ON publication_alerts FOR EACH ROW EXECUTE FUNCTION refuse_site()`,
	} {
		if _, err := db.Exec(context.Background(), statement); err != nil {
			t.Fatal(err)
		}
	}
	logs := captureLogs(t)
	alerts := &fakeAlerter{}
	if _, err := burstBridge(db, alerts, testBursts).handle(context.Background(), json.RawMessage(scheduleEvent)); err != nil {
		t.Fatal(err)
	}
	if stages := failedStages(t, logs); len(alerts.sent) != 2 || !slices.Equal(stages, []string{"query"}) {
		t.Fatalf("sent %q, failures %v", alerts.sent, stages)
	}
}

// blockingAlerter waits for its context to end, as a call that hangs does.
type blockingAlerter struct{}

func (blockingAlerter) Alert(ctx context.Context, _ string) error {
	<-ctx.Done()
	return ctx.Err()
}

// A run has its own deadline: a send that hangs ends with it, and the burst is sent by the next run.
func TestWatchPublicationsDeadline(t *testing.T) {
	db := migratedDB(t)
	seedBurst(t, db)
	logs := captureLogs(t)
	old := publicationWatchTimeout
	publicationWatchTimeout = 200 * time.Millisecond
	t.Cleanup(func() { publicationWatchTimeout = old })
	start := time.Now()
	if _, err := burstBridge(db, blockingAlerter{}, testBursts).handle(context.Background(), json.RawMessage(scheduleEvent)); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("a hanging send held the run for %v", elapsed)
	}
	if stages := failedStages(t, logs); !slices.Equal(stages, []string{"alert"}) {
		t.Fatalf("failures %v", stages)
	}
	alerts := &fakeAlerter{}
	if _, err := burstBridge(db, alerts, testBursts).handle(context.Background(), json.RawMessage(scheduleEvent)); err != nil {
		t.Fatal(err)
	}
	if len(alerts.sent) != 1 {
		t.Fatalf("sent %q after the deadline", alerts.sent)
	}
}
