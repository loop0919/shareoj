package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
)

const poolDigest = "sha256:current"

var poolNow = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

func poolHosts(bursts ...host) []host {
	hosts := []host{{ID: "i-primary", Name: "judge-dev-judge-worker", Role: "primary", State: "running", Digest: poolDigest}}
	for i, h := range bursts {
		h.ID = fmt.Sprintf("i-burst%d", i+2)
		h.Name = fmt.Sprintf("judge-dev-judge-worker-%d", i+2)
		h.Role = "burst"
		if h.Digest == "" {
			h.Digest = poolDigest
		}
		hosts = append(hosts, h)
	}
	return hosts
}

// @ADR-0012
func TestPlanCapacity(t *testing.T) {
	stopped, running := host{State: "stopped"}, host{State: "running"}
	contest := poolNow.Add(3 * time.Hour)
	fallback := poolNow.Add(fallbackHold)
	u := poolNow.Add(72 * time.Hour) // the end of a planned contest's window
	// A burst already held for a planned contest ending at u.
	held := host{State: "running", Hold: u, PlanHold: u}
	stoppedPrimary := host{ID: "i-primary", Role: "primary", State: "stopped", Digest: poolDigest}
	at := func(until time.Time, ids ...string) map[string]time.Time {
		holds := map[string]time.Time{}
		for _, id := range ids {
			holds[id] = until
		}
		return holds
	}
	for _, tc := range []struct {
		name  string
		d     demand
		hosts []host
		want  plan
	}{
		{"idle pool stays stopped", demand{}, poolHosts(stopped, stopped), plan{Target: 1}},
		{
			"automatic contest starts bursts up to three hosts",
			demand{Contest: contest, AutoHosts: 3},
			poolHosts(stopped, stopped, stopped, stopped),
			plan{Target: 3, Holds: at(contest, "i-burst2", "i-burst3"), Starts: []string{"i-burst2", "i-burst3"}},
		},
		{
			"holds are never shortened",
			demand{Contest: contest, AutoHosts: 3},
			poolHosts(host{State: "running", Hold: contest.Add(time.Hour)}, host{State: "running", Hold: poolNow.Add(time.Hour)}),
			plan{Target: 3, Holds: map[string]time.Time{"i-burst3": contest}},
		},
		{"expired contest adds nothing", demand{Contest: poolNow, AutoHosts: 3}, poolHosts(stopped, stopped), plan{Target: 1}},
		{
			"stopped primary with queued work starts a burst host",
			demand{Queued: 1},
			append([]host{stoppedPrimary}, poolHosts(stopped, stopped)[1:]...),
			plan{Target: 1, Holds: map[string]time.Time{"i-burst2": fallback}, Starts: []string{"i-primary", "i-burst2"}},
		},
		{
			"stopped primary without work only restarts itself",
			demand{},
			append([]host{stoppedPrimary}, poolHosts(stopped, stopped)[1:]...),
			plan{Target: 1, Starts: []string{"i-primary"}},
		},
		{
			"backlog adds one more host",
			demand{Waiting: backlogAge},
			poolHosts(stopped, running),
			plan{Target: 1, Holds: map[string]time.Time{"i-burst3": fallback, "i-burst2": fallback}, Starts: []string{"i-burst2"}},
		},
		{"short wait adds nothing", demand{Waiting: backlogAge - time.Second, Queued: 3}, poolHosts(stopped, stopped), plan{Target: 1}},
		{
			"stale host is skipped for a current one",
			demand{Contest: contest, AutoHosts: 3},
			poolHosts(host{State: "stopped", Digest: "sha256:old"}, stopped),
			plan{Target: 3, Holds: map[string]time.Time{"i-burst3": contest}, Starts: []string{"i-burst3"}, Stale: []string{"i-burst2"}},
		},
		{
			"stopping host waits for the next tick",
			demand{Contest: contest, AutoHosts: 3},
			poolHosts(host{State: "stopping"}, stopped),
			plan{Target: 3, Holds: map[string]time.Time{"i-burst3": contest}, Starts: []string{"i-burst3"}},
		},
		{
			"slow start is reported",
			demand{Contest: contest, AutoHosts: 3},
			poolHosts(host{State: "pending", Launched: poolNow.Add(-startTimeout - time.Second)}, host{State: "pending", Launched: poolNow}),
			plan{Target: 3, Holds: map[string]time.Time{"i-burst2": contest, "i-burst3": contest}, Slow: []string{"i-burst2"}},
		},
		{"unrelated hosts are ignored", demand{Contest: contest, AutoHosts: 3}, append(poolHosts(), host{ID: "i-other", State: "stopped"}), plan{Target: 3}},
		{
			"planned contest holds and marks its bursts",
			demand{Planned: []planned{{Target: 5, Until: u}}},
			poolHosts(stopped, stopped, stopped, stopped),
			plan{
				Target: 5, Holds: at(u, "i-burst2", "i-burst3", "i-burst4", "i-burst5"), PlanHolds: at(u, "i-burst2", "i-burst3", "i-burst4", "i-burst5"),
				Starts: []string{"i-burst2", "i-burst3", "i-burst4", "i-burst5"},
			},
		},
		{
			// burst2 is still wanted and already held until u.
			"lower planned target releases only the last burst",
			demand{Planned: []planned{{Target: 2, Until: u}}},
			poolHosts(held, held, held, held),
			plan{Target: 2, Release: "i-burst5"},
		},
		{"cleared plan releases planned hosts", demand{}, poolHosts(held, held), plan{Target: 1, Release: "i-burst3"}},
		{
			// burst2 is still wanted; its plan hold is not shortened, so it is released once the window closes.
			"shortened contest releases its planned host",
			demand{Planned: []planned{{Target: 2, Until: poolNow.Add(time.Hour)}}},
			poolHosts(held, held),
			plan{Target: 2, Release: "i-burst3"},
		},
		{"plan ending on time releases nothing", demand{}, poolHosts(host{State: "running", Hold: poolNow, PlanHold: poolNow}), plan{Target: 1}},
		{"fallback host is never released", demand{}, poolHosts(host{State: "running", Hold: poolNow.Add(20 * time.Minute)}), plan{Target: 1}},
		{"backlog keeps a planned host", demand{Waiting: backlogAge}, poolHosts(held), plan{Target: 1}},
		{
			"wanted host loses its release mark",
			demand{Planned: []planned{{Target: 2, Until: u}}},
			poolHosts(host{State: "running", Hold: poolNow, Release: poolNow.Add(-time.Minute)}),
			plan{Target: 2, Holds: at(u, "i-burst2"), PlanHolds: at(u, "i-burst2"), Keeps: []string{"i-burst2"}},
		},
		{
			"stopped primary is covered by bursts",
			demand{Planned: []planned{{Target: 3, Until: u}}},
			append([]host{stoppedPrimary}, poolHosts(stopped, stopped, stopped, stopped)[1:]...),
			plan{
				Target: 3, Holds: at(u, "i-burst2", "i-burst3", "i-burst4"), PlanHolds: at(u, "i-burst2", "i-burst3", "i-burst4"),
				Starts: []string{"i-primary", "i-burst2", "i-burst3", "i-burst4"},
			},
		},
		{
			"overlapping rules take the larger target and the later hold",
			demand{Contest: contest, AutoHosts: 3, Planned: []planned{{Target: 2, Until: u}}},
			poolHosts(stopped, stopped, stopped, stopped),
			plan{
				Target: 3, Holds: map[string]time.Time{"i-burst2": u, "i-burst3": contest}, PlanHolds: at(u, "i-burst2"),
				Starts: []string{"i-burst2", "i-burst3"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.d.Now = poolNow
			got := planCapacity(tc.d, tc.hosts, poolDigest)
			if tc.want.Holds == nil {
				tc.want.Holds = map[string]time.Time{}
			}
			if tc.want.PlanHolds == nil {
				tc.want.PlanHolds = map[string]time.Time{}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// @ADR-0056
func TestSpareIsNeverCountedOrStarted(t *testing.T) {
	hosts := []host{{Role: "primary", State: "running", Digest: poolDigest}, {Role: "spare", State: "running", Digest: poolDigest}}
	if poolSize(hosts) != 1 || judgingHosts(hosts, poolDigest) != 1 {
		t.Fatal("spare counted as serving")
	}
	hosts[1].State = "stopped"
	if p := planCapacity(demand{Queued: 100}, hosts, poolDigest); len(p.Starts) != 0 {
		t.Fatal(p)
	}
}

func TestJudgingHostsCountsRunningHostsOfTheDigest(t *testing.T) {
	hosts := poolHosts(host{State: "running"}, host{State: "running", Digest: "sha256:old"}, host{State: "pending"},
		host{State: "stopped"}, host{State: "running", Digest: ""}, host{State: "stopping"})
	// The primary and the first burst; poolHosts gives the burst without a digest the current one.
	if got := judgingHosts(hosts, poolDigest); got != 3 {
		t.Fatalf("judging hosts: %d", got)
	}
	hosts[0].State = "stopped"
	if got := judgingHosts(hosts, poolDigest); got != 2 {
		t.Fatalf("judging hosts without the primary: %d", got)
	}
	if got := judgingHosts(nil, poolDigest); got != 0 {
		t.Fatalf("empty pool: %d", got)
	}
	// A bridge without a digest matches no host, not the untagged ones.
	if got := judgingHosts([]host{{Role: "burst", State: "running"}}, ""); got != 0 {
		t.Fatalf("no digest: %d", got)
	}
}

func TestAdmitWindows(t *testing.T) {
	at := func(hours float64) time.Time { return poolNow.Add(time.Duration(hours * float64(time.Hour))) }
	contest := func(start float64) window { return window{Opens: at(start - 0.5), Closes: at(start + 3.25)} }
	until, capped := admitWindows([]window{contest(-10), contest(-5), contest(0)}, poolNow)
	if !until.IsZero() || !capped {
		t.Fatal("a third contest window within 24 hours must be capped")
	}
	until, capped = admitWindows([]window{contest(-25), contest(-5), contest(0)}, poolNow)
	if !until.IsZero() || !capped {
		t.Fatal("the budget counts every admitted window closing within 24 hours")
	}
	until, capped = admitWindows([]window{contest(-30), contest(0), {Opens: at(-0.1), Closes: at(1)}}, poolNow)
	if !until.Equal(at(3.25)) || capped {
		t.Fatalf("an old window must not consume today's budget: %v %v", until, capped)
	}
}

type fakeFleet struct {
	hosts []host
	calls []string
	start map[string]error
	tag   map[string]error // by tag key: a call writing that key fails
}

func (f *fakeFleet) Hosts(context.Context) ([]host, error) {
	f.calls = append(f.calls, "hosts")
	return f.hosts, nil
}

func (f *fakeFleet) Hold(_ context.Context, ids []string, until time.Time) error {
	f.calls = append(f.calls, "hold "+strings.Join(ids, ",")+" "+until.Format(time.RFC3339))
	return nil
}

func (f *fakeFleet) Tag(_ context.Context, ids []string, tags map[string]string) error {
	var pairs []string
	for _, key := range slices.Sorted(maps.Keys(tags)) {
		pairs = append(pairs, key+"="+tags[key])
	}
	f.calls = append(f.calls, "tag "+strings.Join(ids, ",")+" "+strings.Join(pairs, ","))
	for key := range tags {
		if err := f.tag[key]; err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeFleet) Start(_ context.Context, id string) error {
	f.calls = append(f.calls, "start "+id)
	return f.start[id]
}

func captureLogs(t *testing.T) *bytes.Buffer {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &out
}

func logEvents(t *testing.T, out *bytes.Buffer) []map[string]any {
	var events []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	return events
}

func TestExecuteHoldsBeforeStartingAndRetriesStateChanges(t *testing.T) {
	out := captureLogs(t)
	fleet := &fakeFleet{start: map[string]error{"i-b": errRetry}}
	c := capacity{fleet: fleet}
	until := poolNow.Add(time.Hour)
	p := plan{
		Holds: map[string]time.Time{"i-b": until, "i-a": until}, PlanHolds: map[string]time.Time{"i-b": until, "i-a": until},
		Keeps: []string{"i-a"}, Starts: []string{"i-a", "i-b"}, Release: "i-e", Stale: []string{"i-c"}, Slow: []string{"i-d"},
	}
	if err := c.execute(context.Background(), p, poolNow); err != nil {
		t.Fatal(err)
	}
	now := poolNow.Format(time.RFC3339)
	want := []string{
		"hold i-a,i-b " + until.Format(time.RFC3339),
		"start i-a", "start i-b",
		"tag i-a JudgeRelease=",
		"tag i-a,i-b JudgePlanHoldUntil=" + until.Format(time.RFC3339),
		"tag i-e JudgeHoldUntil=" + now + ",JudgePlanHoldUntil=,JudgeRelease=" + now,
	}
	if !reflect.DeepEqual(fleet.calls, want) {
		t.Fatalf("calls %v, want %v", fleet.calls, want)
	}
	var reasons []any
	for _, event := range logEvents(t, out) {
		reasons = append(reasons, event["event"], event["reason"])
		if event["event"] == "capacity_release" && event["instanceId"] != "i-e" {
			t.Fatalf("release event %v", event)
		}
	}
	wantEvents := []any{"capacity_start", nil, "failure", "capacity_stale_instance", "failure", "capacity_start_timeout", "capacity_release", nil}
	if !reflect.DeepEqual(reasons, wantEvents) {
		t.Fatalf("events %v, want %v", reasons, wantEvents)
	}
	fleet.calls = nil
	fleet.start["i-a"] = errors.New("InsufficientInstanceCapacity")
	if err := c.execute(context.Background(), plan{Starts: []string{"i-a"}, Release: "i-e"}, poolNow); err == nil {
		t.Fatal("a failed start must be reported")
	}
	// A tick that failed to bring hosts up releases none.
	if !reflect.DeepEqual(fleet.calls, []string{"start i-a"}) {
		t.Fatalf("calls after a failed start %v", fleet.calls)
	}
}

func TestExecuteGoesOnPastAFailedStart(t *testing.T) {
	fleet := &fakeFleet{start: map[string]error{"i-a": errors.New("InsufficientInstanceCapacity"), "i-c": errors.New("Unsupported")}}
	c := capacity{fleet: fleet}
	until := poolNow.Add(time.Hour)
	p := plan{PlanHolds: map[string]time.Time{"i-b": until}, Keeps: []string{"i-b"}, Starts: []string{"i-a", "i-b", "i-c"}, Release: "i-e"}
	err := c.execute(context.Background(), p, poolNow)
	if err == nil || !strings.Contains(err.Error(), "InsufficientInstanceCapacity") || !strings.Contains(err.Error(), "Unsupported") {
		t.Fatalf("every failed start must be reported: %v", err)
	}
	// The other hosts start and get their tags; a tick that failed to bring a host up releases none.
	want := []string{"start i-a", "start i-b", "start i-c", "tag i-b JudgeRelease=", "tag i-b JudgePlanHoldUntil=" + until.Format(time.RFC3339)}
	if !reflect.DeepEqual(fleet.calls, want) {
		t.Fatalf("calls %v, want %v", fleet.calls, want)
	}
}

func TestExecuteStartsHostsWhenTheNewTagsFail(t *testing.T) {
	// The keys added with plans may not be writable yet, as when IAM lags the first apply.
	until := poolNow.Add(time.Hour)
	p := plan{
		Holds: map[string]time.Time{"i-a": until, "i-b": until}, PlanHolds: map[string]time.Time{"i-a": until, "i-b": until},
		Keeps: []string{"i-b"}, Starts: []string{"i-a", "i-b"}, Release: "i-e",
	}
	planHolds := "tag i-a,i-b JudgePlanHoldUntil=" + until.Format(time.RFC3339)
	for _, key := range []string{releaseTag, planHoldTag} {
		t.Run(key, func(t *testing.T) {
			fleet := &fakeFleet{tag: map[string]error{key: errors.New("UnauthorizedOperation")}}
			c := capacity{fleet: fleet}
			if err := c.execute(context.Background(), p, poolNow); err == nil {
				t.Fatal("a failed tag must be reported")
			}
			want := []string{"hold i-a,i-b " + until.Format(time.RFC3339), "start i-a", "start i-b", "tag i-b JudgeRelease=", planHolds}
			if !reflect.DeepEqual(fleet.calls, want) {
				t.Fatalf("calls %v, want %v", fleet.calls, want)
			}
		})
	}
}

func TestEC2FleetReadsTagsAndMapsStateErrors(t *testing.T) {
	var forms []url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(data))
		forms = append(forms, form)
		w.Header().Set("Content-Type", "text/xml")
		switch form.Get("Action") {
		case "DescribeInstances":
			_, _ = fmt.Fprint(w, `<DescribeInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>r</requestId><reservationSet><item><reservationId>r-1</reservationId><instancesSet><item>
<instanceId>i-0123456789abcdef0</instanceId><instanceState><code>80</code><name>stopped</name></instanceState><launchTime>2026-10-01T11:00:00.000Z</launchTime>
<tagSet><item><key>Name</key><value>judge-dev-judge-worker-2</value></item><item><key>JudgeRole</key><value>burst</value></item>
<item><key>JudgeInstalledDigest</key><value>sha256:current</value></item><item><key>JudgeHoldUntil</key><value>2026-10-01T15:00:00Z</value></item>
<item><key>JudgePlanHoldUntil</key><value>2026-10-01T18:00:00Z</value></item><item><key>JudgeRelease</key><value></value></item></tagSet>
</item></instancesSet></item></reservationSet></DescribeInstancesResponse>`)
		case "CreateTags":
			_, _ = fmt.Fprint(w, `<CreateTagsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>r</requestId><return>true</return></CreateTagsResponse>`)
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `<Response><Errors><Error><Code>IncorrectInstanceState</Code><Message>stopping</Message></Error></Errors><RequestID>r</RequestID></Response>`)
		}
	}))
	defer server.Close()
	cfg := aws.Config{Region: "ap-northeast-1", Credentials: credentials.NewStaticCredentialsProvider("test", "test", "")}
	f := ec2Fleet{pool: "judge-dev", client: ec2.NewFromConfig(cfg, func(o *ec2.Options) {
		o.BaseEndpoint = aws.String(server.URL)
		o.RetryMaxAttempts = 1
	})}
	ctx := context.Background()
	hosts, err := f.Hosts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []host{{
		ID: "i-0123456789abcdef0", Name: "judge-dev-judge-worker-2", Role: "burst", State: "stopped", Digest: "sha256:current",
		Hold: time.Date(2026, 10, 1, 15, 0, 0, 0, time.UTC), PlanHold: time.Date(2026, 10, 1, 18, 0, 0, 0, time.UTC),
		Launched: time.Date(2026, 10, 1, 11, 0, 0, 0, time.UTC),
	}}
	if !reflect.DeepEqual(hosts, want) {
		t.Fatalf("hosts %+v", hosts)
	}
	if forms[0].Get("Filter.1.Name") != "tag:JudgePool" || forms[0].Get("Filter.1.Value.1") != "judge-dev" {
		t.Fatalf("pool filter missing: %v", forms[0])
	}
	if err := f.Hold(ctx, []string{"i-0123456789abcdef0"}, time.Date(2026, 10, 1, 21, 0, 0, 0, time.FixedZone("JST", 9*3600))); err != nil {
		t.Fatal(err)
	}
	if forms[1].Get("Tag.1.Key") != holdTag || forms[1].Get("Tag.1.Value") != "2026-10-01T12:00:00Z" {
		t.Fatalf("hold tag %v", forms[1])
	}
	// Several tags go in one call, so a release never leaves a host half marked.
	if err := f.Tag(ctx, []string{"i-0123456789abcdef0"}, map[string]string{releaseTag: "", planHoldTag: "2026-10-01T18:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if len(forms) != 3 || forms[2].Get("Tag.1.Key") != planHoldTag || forms[2].Get("Tag.1.Value") != "2026-10-01T18:00:00Z" ||
		forms[2].Get("Tag.2.Key") != releaseTag || !forms[2].Has("Tag.2.Value") || forms[2].Get("Tag.2.Value") != "" {
		t.Fatalf("tags %v", forms[2:])
	}
	if err := f.Start(ctx, "i-0123456789abcdef0"); !errors.Is(err, errRetry) {
		t.Fatalf("state change must be retried later: %v", err)
	}
}

func TestCapacityRunsOnlyOnScheduleAndReadsDemand(t *testing.T) {
	ctx := context.Background()
	db := migratedDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO user_profiles(owner_id,handle) SELECT 'user'||n,'user'||n FROM generate_series(0,10) n`)
	contest := func(id string, start, end string, participants int) {
		exec(`INSERT INTO contests(id,owner_id,title,description,starts_at,ends_at) VALUES ($1,'user0','c','',clock_timestamp()+$2::interval,clock_timestamp()+$3::interval)`, id, start, end)
		exec(`INSERT INTO contest_participants(contest_id,owner_id) SELECT $1,'user'||n FROM generate_series(1,$2::int) n`, id, participants)
	}
	contest("aaaaaaaa-0000-4000-8000-000000000001", "10 minutes", "2 hours", 10)
	contest("aaaaaaaa-0000-4000-8000-000000000002", "10 minutes", "5 hours", 9)
	contest("aaaaaaaa-0000-4000-8000-000000000003", "50 minutes", "5 hours", 10)
	// A hidden contest takes no submissions, so it holds no hosts.
	contest("aaaaaaaa-0000-4000-8000-000000000004", "10 minutes", "5 hours", 10)
	exec(`UPDATE contests SET hidden_at=clock_timestamp() WHERE id='aaaaaaaa-0000-4000-8000-000000000004'`)
	submission := func(id, status, dispatched string) {
		exec(`INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,judge_attempt,status,dispatched_at)
 VALUES ($1,'user1',$1,1,'test','cpp17-isolate','source','{}',gen_random_uuid(),$2,clock_timestamp()-$3::interval)`, id, status, dispatched)
	}
	submission("bbbbbbbb-0000-4000-8000-000000000001", "QUEUED", "3 minutes")
	submission("bbbbbbbb-0000-4000-8000-000000000002", "RUNNING", "1 hour")
	exec(`INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,judge_attempt)
 VALUES ('bbbbbbbb-0000-4000-8000-000000000003','user1','bbbbbbbb-0000-4000-8000-000000000003',1,'test','cpp17-isolate','source','{}',gen_random_uuid())`)
	d, err := loadDemand(ctx, db, 10, 3)
	if err != nil {
		t.Fatal(err)
	}
	if d.Queued != 1 || d.Waiting < 179*time.Second || d.Waiting > 10*time.Minute || d.Capped {
		t.Fatalf("queue demand %+v", d)
	}
	if got := d.Contest.Sub(d.Now); got < 2*time.Hour+14*time.Minute || got > 2*time.Hour+15*time.Minute {
		t.Fatalf("contest hold ends %v after now", got)
	}
	// Leave nothing for dispatch, which would otherwise need S3 and SQS.
	exec(`UPDATE submissions SET status='DONE' WHERE dispatched_at IS NULL`)
	fleet := &fakeFleet{hosts: poolHosts(host{State: "stopped"})}
	b := bridge{db: db, runtime: poolDigest, capacity: &capacity{fleet: fleet, minParticipants: 10, defaultHosts: 3}}
	logs := captureLogs(t)
	for _, raw := range []string{`{}`, `{"source":"aws.events","detail-type":"Other"}`} {
		if _, err := b.handle(ctx, json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if len(fleet.calls) != 0 {
		t.Fatalf("a wake-up called EC2: %v", fleet.calls)
	}
	if _, err := b.handle(ctx, json.RawMessage(`{"source":"aws.events","detail-type":"Scheduled Event"}`)); err != nil {
		t.Fatal(err)
	}
	if len(fleet.calls) != 3 || fleet.calls[0] != "hosts" || !strings.HasPrefix(fleet.calls[1], "hold i-burst2 ") || fleet.calls[2] != "start i-burst2" {
		t.Fatalf("schedule calls %v", fleet.calls)
	}
	// The schedule also records how many hosts judge: the primary only, the burst being stopped.
	var judging int
	var age time.Duration
	if err := db.QueryRow(ctx, `SELECT judging_hosts,clock_timestamp()-observed_at FROM judge_pool_status`).Scan(&judging, &age); err != nil || judging != 1 || age < 0 || age > time.Minute {
		t.Fatalf("pool status %d, %v, %v", judging, age, err)
	}
	var pool, target, minParticipants, defaultHosts int
	if err := db.QueryRow(ctx, `SELECT pool_hosts,target_hosts,min_participants,default_hosts FROM judge_pool_status`).Scan(&pool, &target, &minParticipants, &defaultHosts); err != nil ||
		pool != 2 || target != 3 || minParticipants != 10 || defaultHosts != 3 {
		t.Fatalf("saved settings %d %d %d %d, %v", pool, target, minParticipants, defaultHosts, err)
	}
	targetLogs := func() int {
		n := 0
		for _, e := range logEvents(t, logs) {
			if e["event"] == "capacity_target" {
				n++
				if e["target"] != float64(3) || e["peak"] != float64(3) {
					t.Fatalf("capacity_target %v", e)
				}
			}
		}
		return n
	}
	if n := targetLogs(); n != 1 {
		t.Fatalf("capacity_target logged %d times after the first run", n)
	}
	logs.Reset()
	if _, err := b.handle(ctx, json.RawMessage(`{"source":"aws.events","detail-type":"Scheduled Event"}`)); err != nil {
		t.Fatal(err)
	}
	if n := targetLogs(); n != 0 {
		t.Fatalf("capacity_target logged %d times with the target unchanged", n)
	}
	fleet.calls = nil
	// A count that cannot be saved must not keep the hosts from starting.
	exec(`ALTER TABLE judge_pool_status RENAME TO judge_pool_status_gone`)
	fleet.calls = nil
	if err := b.capacity.apply(ctx, db, poolDigest); err == nil {
		t.Fatal("a count that was not saved must be reported")
	}
	if len(fleet.calls) != 3 || fleet.calls[2] != "start i-burst2" {
		t.Fatalf("schedule calls without the status table %v", fleet.calls)
	}
}

// @ADR-0052
func TestLoadDemandReadsPlans(t *testing.T) {
	ctx := context.Background()
	db := migratedDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO user_profiles(owner_id,handle) SELECT 'user'||n,'user'||n FROM generate_series(0,10) n`)
	const auto, plannedID = "aaaaaaaa-0000-4000-8000-000000000011", "aaaaaaaa-0000-4000-8000-000000000012"
	contest := func(id, start, end string) {
		exec(`INSERT INTO contests(id,owner_id,title,description,starts_at,ends_at) VALUES ($1,'user0','c','',clock_timestamp()+$2::interval,clock_timestamp()+$3::interval)`, id, start, end)
		exec(`INSERT INTO contest_participants(contest_id,owner_id) SELECT $1,'user'||n FROM generate_series(1,10) n`, id)
	}
	contest(auto, "10 minutes", "2 hours")
	contest(plannedID, "-40 minutes", "3 days")
	exec(`INSERT INTO contest_capacity_plans(contest_id,max_hosts,min_hosts) VALUES ($1,5,2)`, plannedID)
	exec(`INSERT INTO judge_load_samples(observed_at,load) VALUES (clock_timestamp()-interval '10 minutes',3)`)
	d, err := loadDemand(ctx, db, 10, 3)
	if err != nil {
		t.Fatal(err)
	}
	if d.AutoHosts != 3 || d.Peak != 3 {
		t.Fatalf("auto hosts %d, peak %d", d.AutoHosts, d.Peak)
	}
	// The contest with a plan leaves the automatic rule: only the other contest's window ends the hold.
	if got := d.Contest.Sub(d.Now); got < 2*time.Hour+14*time.Minute || got > 2*time.Hour+15*time.Minute {
		t.Fatalf("contest hold ends %v after now", got)
	}
	var end time.Time
	if err := db.QueryRow(ctx, `SELECT ends_at+interval '15 minutes' FROM contests WHERE id=$1`, plannedID).Scan(&end); err != nil {
		t.Fatal(err)
	}
	// Past the first half hour, the peak of 3 plus one is the target.
	if len(d.Planned) != 1 || d.Planned[0] != (planned{ContestID: plannedID, Target: 4, Until: end}) {
		t.Fatalf("planned %+v, want until %v", d.Planned, end)
	}
	exec(`UPDATE contests SET hidden_at=clock_timestamp() WHERE id=$1`, plannedID)
	d, err = loadDemand(ctx, db, 10, 3)
	if err != nil || len(d.Planned) != 0 {
		t.Fatalf("hidden plan %+v, %v", d.Planned, err)
	}
}

func TestLoadDemandKeepsPlansAtMaxWithoutLoad(t *testing.T) {
	ctx := context.Background()
	db := migratedDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO user_profiles(owner_id,handle) VALUES ('user0','user0')`)
	const id = "aaaaaaaa-0000-4000-8000-000000000021"
	exec(`INSERT INTO contests(id,owner_id,title,description,starts_at,ends_at) VALUES ($1,'user0','c','',clock_timestamp()-interval '40 minutes',clock_timestamp()+interval '3 days')`, id)
	exec(`INSERT INTO contest_capacity_plans(contest_id,max_hosts,min_hosts) VALUES ($1,5,2)`, id)
	exec(`ALTER TABLE judge_load_samples RENAME TO judge_load_samples_gone`)
	logs := captureLogs(t)
	d, err := loadDemand(ctx, db, 10, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Planned) != 1 || d.Planned[0].Target != 5 || d.Peak != -1 {
		t.Fatalf("planned %+v, peak %d", d.Planned, d.Peak)
	}
	if !strings.Contains(logs.String(), "capacity_load_unavailable") {
		t.Fatalf("no capacity_load_unavailable in %s", logs)
	}
	// Plans that cannot be read are an error: an empty list would release every planned host.
	exec(`ALTER TABLE contest_capacity_plans RENAME TO contest_capacity_plans_gone`)
	if _, err := loadDemand(ctx, db, 10, 3); err == nil {
		t.Fatal("unreadable plans must be an error")
	}
}

func TestCapacityAutomaticRuleStartsBursts(t *testing.T) {
	ctx := context.Background()
	db := migratedDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO user_profiles(owner_id,handle) SELECT 'user'||n,'user'||n FROM generate_series(0,10) n`)
	const id = "aaaaaaaa-0000-4000-8000-000000000031"
	exec(`INSERT INTO contests(id,owner_id,title,description,starts_at,ends_at) VALUES ($1,'user0','c','',clock_timestamp()+interval '10 minutes',clock_timestamp()+interval '2 hours')`, id)
	exec(`INSERT INTO contest_participants(contest_id,owner_id) SELECT $1,'user'||n FROM generate_series(1,10) n`, id)
	var end time.Time
	if err := db.QueryRow(ctx, `SELECT ends_at+interval '15 minutes' FROM contests WHERE id=$1`, id).Scan(&end); err != nil {
		t.Fatal(err)
	}
	// Nothing is queued, so the backlog fallback wants no host: the automatic rule alone starts the bursts.
	fleet := &fakeFleet{hosts: poolHosts(host{State: "stopped"}, host{State: "stopped"})}
	c := &capacity{fleet: fleet, minParticipants: 10, defaultHosts: 3}
	if err := c.apply(ctx, db, poolDigest); err != nil {
		t.Fatal(err)
	}
	want := []string{"hosts", "hold i-burst2,i-burst3 " + end.Format(time.RFC3339), "start i-burst2", "start i-burst3"}
	if !slices.Equal(fleet.calls, want) {
		t.Fatalf("calls %v, want %v", fleet.calls, want)
	}
}

func TestContestDefaultHosts(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int
		ok   bool
	}{
		{"", 3, true}, // unset: the default of infra/judge
		{"1", 1, true},
		{"7", 7, true},
		{"0", 0, false},
		{"8", 0, false},
		{"three", 0, false},
	} {
		got, ok := contestDefaultHosts(tc.raw)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("%q: %d, %v", tc.raw, got, ok)
		}
	}
}
