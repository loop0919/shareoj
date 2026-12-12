package main

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	capacityplan "judge/api/internal/capacity"
	"judge/api/internal/submissions"
)

// The pool keeps one primary judge host running and starts burst hosts for
// scheduled contests (ADR 0012). Burst hosts stop themselves after their hold
// expires, so the bridge only starts hosts, extends holds and marks the hosts a
// planned contest no longer needs; it never stops a host.
const (
	holdTag = "JudgeHoldUntil"
	// planHoldTag records how long a planned contest holds a burst host. Only such hosts are released early: the
	// hold alone cannot tell them from the fallback's 30 minutes or the automatic rule's window.
	planHoldTag = "JudgePlanHoldUntil"
	// releaseTag asks a burst host to stop between submissions without waiting to be idle.
	releaseTag         = "JudgeRelease"
	installedDigestTag = "JudgeInstalledDigest"
	fallbackHold       = 30 * time.Minute
	backlogAge         = 2 * time.Minute
	startTimeout       = 5 * time.Minute
)

var errRetry = errors.New("instance state is changing")

type host struct {
	ID, Name, Role, State, Digest     string
	Hold, PlanHold, Release, Launched time.Time
}

type fleet interface {
	Hosts(ctx context.Context) ([]host, error)
	Hold(ctx context.Context, ids []string, until time.Time) error
	Tag(ctx context.Context, ids []string, tags map[string]string) error
	Start(ctx context.Context, id string) error
}

type capacity struct {
	fleet           fleet
	minParticipants int
	defaultHosts    int // hosts the automatic rule wants, the primary included
}

type window = capacityplan.Window

type demand struct {
	Now       time.Time
	Contest   time.Time // latest end of an admitted active contest window; zero when none
	Capped    bool
	Queued    int64
	Waiting   time.Duration // oldest request already sent to SQS and not yet received
	AutoHosts int           // hosts, the primary included, that the automatic rule wants while Contest is open
	Planned   []planned     // contests with a plan whose window is open
	Peak      int           // highest recent load, for the logs; -1 when unknown
}

type planned struct {
	ContestID string
	Target    int
	Until     time.Time
}

type plan struct {
	Target              int                  // hosts, the primary included, that the rules want
	Holds, PlanHolds    map[string]time.Time // JudgeHoldUntil and JudgePlanHoldUntil to extend
	Keeps               []string             // wanted hosts whose release mark is cleared
	Starts, Stale, Slow []string
	Release             string // the burst host to release this tick, if any
}

func (c *capacity) run(ctx context.Context, db *pgxpool.Pool, digest string) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := c.apply(ctx, db, digest); err != nil {
		observe("failure", "platform", "capacity_failed", "", "")
	}
}

func (c *capacity) apply(ctx context.Context, db *pgxpool.Pool, digest string) error {
	d, err := loadDemand(ctx, db, c.minParticipants, c.defaultHosts)
	if err != nil {
		return err
	}
	hosts, err := c.fleet.Hosts(ctx)
	if err != nil {
		return err
	}
	if d.Capped {
		observe("capacity_capped", "", "", "", "")
	}
	p := planCapacity(d, hosts, digest)
	// The target is logged when it changes, so a contest's sizing can be followed without a line a minute.
	var saved *int
	if err := db.QueryRow(ctx, `SELECT target_hosts FROM judge_pool_status`).Scan(&saved); err != nil {
		saved = nil
	}
	if saved == nil || *saved != p.Target {
		ids := make([]string, 0, len(d.Planned))
		for _, pc := range d.Planned {
			ids = append(ids, pc.ContestID)
		}
		observe("capacity_target", "", "", "", "", "target", p.Target, "peak", d.Peak, "contestIds", ids)
	}
	// The hosts first: starting them must not wait for, or fail with, the count saved below.
	executeErr := c.execute(ctx, p, d.Now)
	// Dispatch sizes the room for spare work from the judging count (spareLimit). When it cannot be saved, dispatch
	// falls back to the floor once the saved one is stale. The other columns tell the operator's /capacity what the
	// bridge is running with.
	_, saveErr := db.Exec(ctx, `INSERT INTO judge_pool_status(judging_hosts,observed_at,pool_hosts,target_hosts,min_participants,default_hosts)
 VALUES ($1,clock_timestamp(),$2,$3,$4,$5)
 ON CONFLICT (singleton) DO UPDATE SET judging_hosts=EXCLUDED.judging_hosts,observed_at=EXCLUDED.observed_at,
  pool_hosts=EXCLUDED.pool_hosts,target_hosts=EXCLUDED.target_hosts,min_participants=EXCLUDED.min_participants,default_hosts=EXCLUDED.default_hosts`,
		judgingHosts(hosts, digest), poolSize(hosts), p.Target, c.minParticipants, c.defaultHosts)
	return errors.Join(executeErr, saveErr)
}

// poolSize counts the hosts the pool can bring up: the primary and the burst hosts.
func poolSize(hosts []host) int {
	n := 0
	for _, h := range hosts {
		if h.Role == "primary" || h.Role == "burst" {
			n++
		}
	}
	return n
}

// judgingHosts counts the hosts that can judge: running, with the published runtime installed. A host that is still
// booting counts for the few minutes its worker takes to verify the runtimes; burst hosts start 30 minutes before a
// contest, so the count is right when it matters.
func judgingHosts(hosts []host, digest string) int {
	if digest == "" {
		return 0
	}
	n := 0
	for _, h := range hosts {
		if (h.Role == "primary" || h.Role == "burst") && h.State == "running" && h.Digest == digest {
			n++
		}
	}
	return n
}

func (c *capacity) execute(ctx context.Context, p plan, now time.Time) error {
	// Hold before starting, so a booting worker already sees its hold.
	if err := eachTime(p.Holds, func(ids []string, until time.Time) error {
		return c.fleet.Hold(ctx, ids, until)
	}); err != nil {
		return err
	}
	// A host that cannot start keeps none of the others from starting.
	var startErr error
	for _, id := range p.Starts {
		err := c.fleet.Start(ctx, id)
		if errors.Is(err, errRetry) {
			continue
		}
		if err != nil {
			startErr = errors.Join(startErr, err)
			continue
		}
		observe("capacity_start", "", "", "", "", "instanceId", id)
	}
	// The tags that came with plans follow the starts, so a key the bridge cannot write yet (IAM lagging the first
	// infra/judge apply, for example) keeps no host from starting. A started host ignores a mark older than its boot,
	// and a running one reads its mark once a minute, so clearing the mark of a wanted host can wait for the starts.
	var tagErr error
	if len(p.Keeps) > 0 {
		tagErr = c.fleet.Tag(ctx, p.Keeps, map[string]string{releaseTag: ""})
	}
	tagErr = errors.Join(tagErr, eachTime(p.PlanHolds, func(ids []string, until time.Time) error {
		return c.fleet.Tag(ctx, ids, map[string]string{planHoldTag: stamp(until)})
	}))
	// A stale host would judge every request as JE; only a rollout may bring it back.
	for _, id := range p.Stale {
		observe("failure", "platform", "capacity_stale_instance", "", "", "instanceId", id)
	}
	for _, id := range p.Slow {
		observe("failure", "platform", "capacity_start_timeout", "", "", "instanceId", id)
	}
	if err := errors.Join(startErr, tagErr); err != nil {
		return err
	}
	// Release last, so a tick that failed to bring hosts up or to tag them takes none away. The expired hold stops a
	// worker that does not read the release mark once it is idle; clearing the plan hold keeps the host from being
	// released again.
	if p.Release != "" {
		at := stamp(now)
		if err := c.fleet.Tag(ctx, []string{p.Release}, map[string]string{holdTag: at, planHoldTag: "", releaseTag: at}); err != nil {
			return err
		}
		observe("capacity_release", "", "", "", "", "instanceId", p.Release)
	}
	return nil
}

// eachTime calls fn once per distinct time, earliest first, with the sorted ids that share it.
func eachTime(byID map[string]time.Time, fn func(ids []string, at time.Time) error) error {
	groups := map[time.Time][]string{}
	for id, at := range byID {
		groups[at] = append(groups[at], id)
	}
	for _, at := range slices.SortedFunc(maps.Keys(groups), time.Time.Compare) {
		slices.Sort(groups[at])
		if err := fn(groups[at], at); err != nil {
			return err
		}
	}
	return nil
}

func stamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

func planCapacity(d demand, hosts []host, digest string) plan {
	p := plan{Holds: map[string]time.Time{}, PlanHolds: map[string]time.Time{}}
	active := func(h host) bool { return h.State == "pending" || h.State == "running" }
	rank := func(h host) int {
		switch {
		case active(h):
			return 0
		case h.State == "stopped" && h.Digest == digest:
			return 1
		default:
			return 2
		}
	}
	var bursts []host
	primaryUp := false
	for _, h := range hosts {
		switch h.Role {
		case "primary":
			primaryUp = primaryUp || active(h)
			ensure(&p, h, d.Now, digest)
		case "burst":
			bursts = append(bursts, h)
		}
	}
	// Extra demand extends running hosts before starting stopped ones.
	sort.SliceStable(bursts, func(i, j int) bool {
		if rank(bursts[i]) != rank(bursts[j]) {
			return rank(bursts[i]) < rank(bursts[j])
		}
		return bursts[i].Name < bursts[j].Name
	})
	running := 0
	for _, h := range bursts {
		if active(h) {
			running++
		}
	}
	fallback := 0
	if !primaryUp && d.Queued > 0 {
		fallback = 1
	}
	if d.Waiting >= backlogAge {
		fallback = max(fallback, running+1)
	}
	// Each rule wants hosts, the primary included, until its window closes. The pool grows all at once and keeps
	// what any rule still wants.
	type rule struct {
		hosts   int
		until   time.Time
		planned bool
	}
	var rules []rule
	if d.Contest.After(d.Now) {
		rules = append(rules, rule{d.AutoHosts, d.Contest, false})
	}
	for _, pc := range d.Planned {
		rules = append(rules, rule{pc.Target, pc.Until, true})
	}
	p.Target = 1
	for _, r := range rules {
		p.Target = max(p.Target, r.hosts)
	}
	covered := 0 // the primary counts toward every rule while it is up
	if primaryUp {
		covered = 1
	}
	want, planWant := map[string]time.Time{}, map[string]time.Time{}
	for i, h := range bursts {
		for _, r := range rules {
			if i < r.hosts-covered {
				want[h.ID] = maxTime(want[h.ID], r.until)
				if r.planned {
					planWant[h.ID] = maxTime(planWant[h.ID], r.until)
				}
			}
		}
	}
	for _, h := range bursts[:min(fallback, len(bursts))] {
		want[h.ID] = maxTime(want[h.ID], d.Now.Add(fallbackHold))
	}
	for _, h := range bursts {
		until, ok := want[h.ID]
		if !ok || !ensure(&p, h, d.Now, digest) {
			continue
		}
		// Holds only grow; a release is the one thing that takes a hold back.
		if until.After(h.Hold) {
			p.Holds[h.ID] = until
		}
		if planWant[h.ID].After(h.PlanHold) {
			p.PlanHolds[h.ID] = planWant[h.ID]
		}
		if !h.Release.IsZero() {
			p.Keeps = append(p.Keeps, h.ID)
		}
	}
	// Release at most one host a tick, the last by name, and only a host a planned contest held past now. Hosts
	// brought up by the automatic rule or the fallback stop once their hold expires and they are idle, as before
	// plans existed; a plan that ends on time needs no release either, as its hold expires with it.
	var releaseName string
	for _, h := range bursts {
		if _, ok := want[h.ID]; ok || !active(h) || !h.PlanHold.After(d.Now) {
			continue
		}
		if p.Release == "" || h.Name > releaseName {
			p.Release, releaseName = h.ID, h.Name
		}
	}
	return p
}

// ensure records how to bring a wanted host up and reports whether it will run.
func ensure(p *plan, h host, now time.Time, digest string) bool {
	switch h.State {
	case "running":
		return true
	case "pending":
		if now.Sub(h.Launched) > startTimeout {
			p.Slow = append(p.Slow, h.ID)
		}
		return true
	case "stopped":
		if h.Digest != digest {
			p.Stale = append(p.Stale, h.ID)
			return false
		}
		p.Starts = append(p.Starts, h.ID)
		return true
	default:
		// Stopping hosts are started on a later tick.
		return false
	}
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// Rejudges never start hosts; they wait for spare capacity instead.
func loadDemand(ctx context.Context, db *pgxpool.Pool, minParticipants, defaultHosts int) (demand, error) {
	var d demand
	var waiting float64
	err := db.QueryRow(ctx, `SELECT statement_timestamp(), COUNT(*),
  COALESCE(EXTRACT(EPOCH FROM statement_timestamp()-MIN(dispatched_at)),0)::float8
  FROM submissions WHERE runtime=ANY($1::text[]) AND status='QUEUED' AND dispatched_at IS NOT NULL AND rejudged_at IS NULL`,
		submissions.IsolateRuntimeIDs()).Scan(&d.Now, &d.Queued, &waiting)
	if err != nil {
		return d, err
	}
	d.Waiting = time.Duration(waiting * float64(time.Second))
	// Windows open 30 minutes early and cover at most the first 3 hours, when submissions peak. A hidden contest takes
	// no submissions and opens none.
	rows, err := db.Query(ctx, `SELECT c.starts_at-interval '30 minutes', LEAST(c.ends_at, c.starts_at+interval '3 hours')+interval '15 minutes'
  FROM contests c
  WHERE c.starts_at <= $1::timestamptz+interval '30 minutes' AND c.starts_at > $1::timestamptz-interval '48 hours' AND c.hidden_at IS NULL
    AND (SELECT COUNT(*) FROM contest_participants p WHERE p.contest_id=c.id) >= $2
    AND NOT EXISTS (SELECT 1 FROM contest_capacity_plans p WHERE p.contest_id=c.id)
  ORDER BY 1, 2`, d.Now, minParticipants)
	if err != nil {
		return d, err
	}
	windows, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (window, error) {
		var w window
		return w, row.Scan(&w.Opens, &w.Closes)
	})
	if err != nil {
		return d, err
	}
	d.Contest, d.Capped = admitWindows(windows, d.Now)
	d.AutoHosts = defaultHosts
	// A load that cannot be read keeps plans at their maximum; only the plans must be read, for an empty list would
	// release every planned host.
	d.Peak, err = capacityplan.RecordLoad(ctx, db)
	if err != nil {
		d.Peak = -1
		observe("failure", "platform", "capacity_load_unavailable", "", "")
	}
	// A plan sizes its contest from the start of its window to the end of it, whatever the participants or the budget.
	rows, err = db.Query(ctx, `SELECT c.id::text, c.starts_at, c.ends_at, p.max_hosts, COALESCE(p.min_hosts,0)
  FROM contest_capacity_plans p JOIN contests c ON c.id=p.contest_id
  WHERE c.hidden_at IS NULL AND c.starts_at-interval '30 minutes' <= $1::timestamptz AND c.ends_at+interval '15 minutes' > $1::timestamptz
  ORDER BY c.starts_at, c.id`, d.Now)
	if err != nil {
		return d, err
	}
	d.Planned, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (planned, error) {
		var pc planned
		var start, end time.Time
		var plan capacityplan.Plan
		if err := row.Scan(&pc.ContestID, &start, &end, &plan.Max, &plan.Min); err != nil {
			return pc, err
		}
		pc.Target = plan.Target(start, d.Now, d.Peak)
		pc.Until = capacityplan.PlanWindow(start, end).Closes
		return pc, nil
	})
	return d, err
}

// admitWindows returns the latest end of the admitted windows open at now. Anyone can create contests, so windows are
// admitted in opening order while the admitted total within 24 hours fits the budget.
func admitWindows(windows []window, now time.Time) (until time.Time, capped bool) {
	for i, ok := range capacityplan.Admit(windows) {
		w := windows[i]
		switch {
		case !ok:
			capped = capped || w.Open(now)
		case w.Open(now):
			until = maxTime(until, w.Closes)
		}
	}
	return until, capped
}

type ec2Fleet struct {
	client *ec2.Client
	pool   string
}

func (f ec2Fleet) Hosts(ctx context.Context) ([]host, error) {
	pages := ec2.NewDescribeInstancesPaginator(f.client, &ec2.DescribeInstancesInput{Filters: []ec2types.Filter{
		{Name: aws.String("tag:JudgePool"), Values: []string{f.pool}},
		{Name: aws.String("instance-state-name"), Values: []string{"pending", "running", "stopping", "stopped"}},
	}})
	var hosts []host
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, reservation := range page.Reservations {
			for _, instance := range reservation.Instances {
				h := host{ID: aws.ToString(instance.InstanceId), Launched: aws.ToTime(instance.LaunchTime)}
				if instance.State != nil {
					h.State = string(instance.State.Name)
				}
				for _, tag := range instance.Tags {
					value := aws.ToString(tag.Value)
					switch aws.ToString(tag.Key) {
					case "Name":
						h.Name = value
					case "JudgeRole":
						h.Role = value
					case installedDigestTag:
						h.Digest = value
					case holdTag:
						// An unreadable hold is treated as expired and rewritten.
						h.Hold, _ = time.Parse(time.RFC3339, value)
					case planHoldTag:
						// An empty or unreadable plan hold releases nothing: a host left running costs less than a
						// contest without judges.
						h.PlanHold, _ = time.Parse(time.RFC3339, value)
					case releaseTag:
						// Empty once the host is wanted again.
						h.Release, _ = time.Parse(time.RFC3339, value)
					}
				}
				hosts = append(hosts, h)
			}
		}
	}
	return hosts, nil
}

func (f ec2Fleet) Hold(ctx context.Context, ids []string, until time.Time) error {
	return f.Tag(ctx, ids, map[string]string{holdTag: stamp(until)})
}

// Tag writes the tags in one call, so a release never leaves a host half marked.
func (f ec2Fleet) Tag(ctx context.Context, ids []string, tags map[string]string) error {
	input := &ec2.CreateTagsInput{Resources: ids}
	for _, key := range slices.Sorted(maps.Keys(tags)) {
		input.Tags = append(input.Tags, ec2types.Tag{Key: aws.String(key), Value: aws.String(tags[key])})
	}
	_, err := f.client.CreateTags(ctx, input)
	return err
}

func (f ec2Fleet) Start(ctx context.Context, id string) error {
	_, err := f.client.StartInstances(ctx, &ec2.StartInstancesInput{InstanceIds: []string{id}})
	var api smithy.APIError
	if errors.As(err, &api) && api.ErrorCode() == "IncorrectInstanceState" {
		return errRetry
	}
	return err
}
