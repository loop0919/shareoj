package moderation

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Made-up thresholds for the tests.
var testBursts = BurstConfig{AccountCount: 3, AccountWindow: 10 * time.Minute, SiteCount: 6, SiteWindow: 60 * time.Minute}

// clearPublished unpublishes the fixture so a test starts from nothing public.
func (s storeTest) clearPublished() {
	s.t.Helper()
	s.exec(`UPDATE problem_drafts SET published_draft=NULL,published_at=NULL`)
	s.exec(`UPDATE blog_posts SET published_title=NULL,published_at=NULL`)
	s.exec(`DELETE FROM contest_problems`)
	s.exec(`DELETE FROM contests`)
}

var seq int

func nextID() string {
	seq++
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", 100000+seq)
}

// publishProblem inserts a published problem of owner, published ago before now.
func (s storeTest) publishProblem(owner string, ago time.Duration) string {
	s.t.Helper()
	id := nextID()
	s.exec(`INSERT INTO problem_drafts(id,owner_id,draft,published_draft,published_version,published_at) VALUES($1,$2,'{"title":"t"}','{"title":"problem"}'::jsonb,1,now()-make_interval(secs=>$3))`, id, owner, ago.Seconds())
	return id
}

func (s storeTest) publishPost(owner string, ago time.Duration) string {
	s.t.Helper()
	id := nextID()
	s.exec(`INSERT INTO blog_posts(id,owner_id,title,markdown,published_title,published_markdown,published_version,published_at) VALUES($1,$2,'d','d','post','body',1,now()-make_interval(secs=>$3))`, id, owner, ago.Seconds())
	return id
}

func (s storeTest) createContest(owner string, ago time.Duration) string {
	s.t.Helper()
	id := nextID()
	s.exec(`INSERT INTO contests(id,owner_id,title,description,starts_at,ends_at,created_at) VALUES($1,$2,'contest','',now()+interval '1 day',now()+interval '2 days',now()-make_interval(secs=>$3))`, id, owner, ago.Seconds())
	return id
}

func (s storeTest) bursts(cfg BurstConfig) []Burst {
	s.t.Helper()
	out, err := s.store.Bursts(s.ctx, cfg)
	if err != nil {
		s.t.Fatal(err)
	}
	return out
}

func TestBursts(t *testing.T) {
	s := newStoreTest(t)
	s.clearPublished()
	min := time.Minute

	s.publishProblem("alice", 4*min)
	s.publishProblem("alice", 3*min)
	if got := s.bursts(testBursts); len(got) != 0 {
		t.Fatalf("two publications: %+v", got)
	}
	s.publishPost("alice", 1*min)
	got := s.bursts(testBursts)
	if len(got) != 1 {
		t.Fatalf("bursts = %+v", got)
	}
	b := got[0]
	if b.Site || b.Owner != "alice" || b.Handle != "alice" || b.Problems != 2 || b.Posts != 1 || b.Contests != 0 || b.Window != 10*min {
		t.Errorf("burst = %+v", b)
	}
	if b.RegisteredAt.IsZero() || len(b.Items) != 3 || b.Items[0].Kind != "post" || b.Items[1].Kind != "problem" || b.Items[2].Kind != "problem" {
		t.Errorf("items = %+v registered %v", b.Items, b.RegisteredAt)
	}
	if again := s.bursts(testBursts); len(again) != 0 {
		t.Errorf("reported again: %+v", again)
	}
	s.exec(`UPDATE publication_alerts SET alerted_at=now()-interval '61 minutes'`)
	if again := s.bursts(testBursts); len(again) != 1 {
		t.Errorf("after the cooldown: %+v", again)
	}
}

func TestBurstsOutsideWindow(t *testing.T) {
	s := newStoreTest(t)
	s.clearPublished()
	s.publishProblem("alice", 11*time.Minute)
	s.publishProblem("alice", 2*time.Minute)
	s.publishProblem("alice", 1*time.Minute)
	if got := s.bursts(testBursts); len(got) != 0 {
		t.Errorf("an 11 minute old publication counted: %+v", got)
	}
}

func TestBurstsSkipsContestProblems(t *testing.T) {
	s := newStoreTest(t)
	s.clearPublished()
	c := s.createContest("alice", 3*time.Hour)
	for i := 0; i < 8; i++ {
		id := s.publishProblem("alice", time.Minute)
		s.exec(`INSERT INTO contest_problems(contest_id,problem_id,position,points,draft,problem_version) VALUES($1,$2,$3,100,'{}',1)`, c, id, i)
	}
	if got := s.bursts(testBursts); len(got) != 0 {
		t.Errorf("contest problems counted: %+v", got)
	}
}

func TestBurstsCountsScheduledPublication(t *testing.T) {
	s := newStoreTest(t)
	s.clearPublished()
	for i := 0; i < 3; i++ {
		id := s.publishProblem("alice", time.Minute)
		s.exec(`UPDATE problem_drafts SET scheduled_at=now()-interval '1 minute',scheduled_draft=draft,scheduled_version=1 WHERE id=$1`, id)
	}
	if got := s.bursts(testBursts); len(got) != 1 || got[0].Problems != 3 {
		t.Errorf("scheduled publications: %+v", got)
	}
}

func TestBurstsSkipsHiddenAndSuspended(t *testing.T) {
	s := newStoreTest(t)
	s.clearPublished()
	for i := 0; i < 3; i++ {
		id := s.createContest("alice", time.Minute)
		s.exec(`UPDATE contests SET hidden_at=now() WHERE id=$1`, id)
	}
	if got := s.bursts(testBursts); len(got) != 0 {
		t.Errorf("hidden contests counted: %+v", got)
	}
	s.publishProblem("mallory", time.Minute)
	s.publishPost("mallory", time.Minute)
	s.createContest("mallory", time.Minute)
	s.suspend("mallory")
	if got := s.bursts(testBursts); len(got) != 0 {
		t.Errorf("suspended account counted: %+v", got)
	}
}

func TestBurstsSite(t *testing.T) {
	s := newStoreTest(t)
	s.clearPublished()
	for _, o := range []string{"alice", "alice", "bob", "bob", "mallory", "mallory"} {
		s.publishPost(o, 20*time.Minute)
	}
	s.publishProblem("bob", 30*time.Minute)
	got := s.bursts(testBursts)
	if len(got) != 1 || !got[0].Site {
		t.Fatalf("bursts = %+v", got)
	}
	b := got[0]
	if b.Owner != "" || b.Window != 60*time.Minute || b.Posts != 6 || b.Problems != 1 || len(b.Items) != 0 {
		t.Errorf("site burst = %+v", b)
	}
	if len(b.Top) != 3 || b.Top[0] != (Count{"bob", 3}) || b.Top[1].Total != 2 || b.Top[2].Total != 2 {
		t.Errorf("top = %+v", b.Top)
	}
}

func TestBurstsDisabled(t *testing.T) {
	s := newStoreTest(t)
	s.clearPublished()
	for i := 0; i < 8; i++ {
		s.publishPost("alice", time.Minute)
	}
	for _, cfg := range []BurstConfig{{}, {AccountCount: 3}, {AccountWindow: time.Hour}, {SiteCount: 3}, {SiteWindow: time.Hour}} {
		if got := s.bursts(cfg); len(got) != 0 {
			t.Errorf("%+v: %+v", cfg, got)
		}
	}
	s.holds("nothing recorded", `SELECT NOT EXISTS(SELECT 1 FROM publication_alerts)`)
	// A disabled check leaves the other one working.
	if got := s.bursts(BurstConfig{SiteCount: 3, SiteWindow: time.Hour}); len(got) != 1 || !got[0].Site {
		t.Errorf("site only: %+v", got)
	}
}

// dave deleted his account: his profile has deleted_at and the placeholder handle.
func TestBurstsDeletedOwner(t *testing.T) {
	s := newStoreTest(t)
	s.clearPublished()
	s.holds("dave deleted", `SELECT deleted_at IS NOT NULL AND handle=$1 FROM user_profiles WHERE owner_id='dave'`, daveHandle)
	var newest string
	for i := 0; i < 3; i++ {
		newest = s.publishPost("dave", time.Duration(3-i)*time.Minute)
	}
	got := s.bursts(testBursts)
	if len(got) != 1 || got[0].Owner != "dave" || got[0].Handle != "" {
		t.Fatalf("deleted owner: %+v", got)
	}
	const site = "https://www.share-oj.net"
	message := got[0].Message(site)
	if !strings.HasSuffix(message, "\n停止するには: `/ban target:"+site+"/blog/"+newest+"`") || strings.Contains(message, daveHandle) {
		t.Errorf("deleted owner's message:\n%s", message)
	}
}

// A burst whose message could not be sent is unmarked, and the next call returns it again.
func TestBurstsUnmark(t *testing.T) {
	s := newStoreTest(t)
	s.clearPublished()
	for _, o := range []string{"alice", "alice", "alice", "bob", "bob", "mallory"} {
		s.publishPost(o, time.Minute)
	}
	got := s.bursts(testBursts)
	if len(got) != 2 || got[0].Owner != "alice" || !got[1].Site {
		t.Fatalf("bursts = %+v", got)
	}
	for _, b := range got {
		if err := s.store.Unmark(s.ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	if again := s.bursts(testBursts); len(again) != 2 || again[0].Owner != "alice" || !again[1].Site {
		t.Errorf("after unmarking: %+v", again)
	}
	if again := s.bursts(testBursts); len(again) != 0 {
		t.Errorf("marked again, yet reported: %+v", again)
	}
}

// When recording a later subject fails, the bursts recorded before it are returned with the error, to be sent.
func TestBurstsReturnsMarkedOnFailure(t *testing.T) {
	s := newStoreTest(t)
	s.clearPublished()
	s.exec(`CREATE FUNCTION refuse_site() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN IF NEW.subject='site' THEN RAISE EXCEPTION 'refused'; END IF; RETURN NEW; END $$`)
	s.exec(`CREATE TRIGGER refuse_site BEFORE INSERT OR UPDATE ON publication_alerts FOR EACH ROW EXECUTE FUNCTION refuse_site()`)
	for _, o := range []string{"alice", "alice", "alice", "bob", "bob", "mallory"} {
		s.publishPost(o, time.Minute)
	}
	got, err := s.store.Bursts(s.ctx, testBursts)
	if err == nil || len(got) != 1 || got[0].Owner != "alice" {
		t.Fatalf("bursts = %+v, %v", got, err)
	}
	s.holds("alice marked", `SELECT EXISTS(SELECT 1 FROM publication_alerts WHERE subject='alice')`)
}

func TestBurstMessage(t *testing.T) {
	const site = "https://www.share-oj.net"
	registered := time.Date(2026, 11, 29, 3, 34, 0, 0, time.UTC)
	b := Burst{Owner: "o", Handle: "alice", RegisteredAt: registered, Window: 10 * time.Minute, Problems: 5, Contests: 1,
		Items: []Published{{"problem", "id1", "題名"}}}
	want := "公開の急増\nユーザーID: `alice`（登録 2026-11-29 12:34 JST）\n直近10分: 問題 5、記事 0、コンテスト 1\n- `題名` <https://www.share-oj.net/problems/id1>\n停止するには: `/ban target:https://www.share-oj.net/problems/id1`"
	if got := b.Message(site); got != want {
		t.Errorf("account:\n%s\nwant:\n%s", got, want)
	}

	sb := Burst{Site: true, Window: time.Hour, Problems: 12, Posts: 2, Contests: 3, Top: []Count{{"alice", 6}, {"bob", 5}, {"", 4}}}
	want = "公開の急増（サイト全体）\n直近60分: 問題 12、記事 2、コンテスト 3\n多いアカウント: `alice` 6、`bob` 5、退会したユーザー 4"
	if got := sb.Message(site); got != want {
		t.Errorf("site:\n%s\nwant:\n%s", got, want)
	}

	d := Burst{Owner: "o", Window: 10 * time.Minute, Posts: 3, Items: []Published{{"post", "b1", "x"}, {"contest", "c1", "y"}}}
	want = "公開の急増\nユーザーID: 退会したユーザー\n直近10分: 問題 0、記事 3、コンテスト 0\n- `x` <https://www.share-oj.net/blog/b1>\n- `y` <https://www.share-oj.net/contests/c1>\n停止するには: `/ban target:https://www.share-oj.net/blog/b1`"
	if got := d.Message(site); got != want {
		t.Errorf("deleted:\n%s\nwant:\n%s", got, want)
	}

	// A handle with underscores, which Discord reads as emphasis, is shown as code, and the command names an item.
	under := Burst{Owner: "o", Handle: "a__b__c", RegisteredAt: registered, Window: 10 * time.Minute, Posts: 2,
		Items: []Published{{"post", "b2", "new"}, {"post", "b1", "old"}}}
	want = "公開の急増\nユーザーID: `a__b__c`（登録 2026-11-29 12:34 JST）\n直近10分: 問題 0、記事 2、コンテスト 0\n- `new` <https://www.share-oj.net/blog/b2>\n- `old` <https://www.share-oj.net/blog/b1>\n停止するには: `/ban target:https://www.share-oj.net/blog/b2`"
	if got := under.Message(site); got != want {
		t.Errorf("underscores:\n%s\nwant:\n%s", got, want)
	}
	siteUnder := Burst{Site: true, Window: time.Hour, Posts: 6, Top: []Count{{"a__b__c", 6}}}
	if got := siteUnder.Message(site); !strings.HasSuffix(got, "\n多いアカウント: `a__b__c` 6") {
		t.Errorf("site with underscores:\n%s", got)
	}

	titles := []string{"a`b", "@everyone", "https://evil.example", "line1\nline2\r\n`x`", "", strings.Repeat("あ", 200), "a b\tc"}
	for _, title := range titles {
		one := Burst{Handle: "h", Window: time.Minute, Items: []Published{{"problem", "i", title}}}
		line := strings.Split(one.Message(site), "\n")[3]
		inner, ok := strings.CutPrefix(line, "- `")
		if !ok {
			t.Fatalf("title %q: line %q", title, line)
		}
		inner, _, ok = strings.Cut(inner, "` <")
		if !ok || strings.ContainsAny(inner, "`\n\r ") || len([]rune(inner)) > 80 || inner == "" {
			t.Errorf("title %q rendered as %q", title, inner)
		}
	}
	empty := Burst{Window: time.Minute, Items: []Published{{"post", "i", ""}}}
	if got := empty.Message(site); !strings.Contains(got, "`（題名なし）`") {
		t.Errorf("empty title: %s", got)
	}
	tick := Burst{Handle: "a", Window: time.Minute, Items: []Published{{"post", "i", "a`b"}}}
	if got := tick.Message(site); !strings.Contains(got, "`a'b`") {
		t.Errorf("backtick: %s", got)
	}

	var many []Published
	for i := 0; i < 7; i++ {
		many = append(many, Published{"post", fmt.Sprint(i), "t"})
	}
	seven := Burst{Handle: "h", Window: time.Minute, Items: many}
	if n := strings.Count(seven.Message(site), "\n- "); n != 5 {
		t.Errorf("item lines = %d", n)
	}
}
