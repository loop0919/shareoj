package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"judge/api/internal/capacity"
	"judge/api/internal/moderation"
)

// Made-up contests. The first runs in the far future, so that the replies can be compared as they are.
const (
	newYearContest = "d1600000-0000-4000-8000-000000000001"
	secondContest  = "d1600000-0000-4000-8000-000000000002"
	fewContest     = "d1600000-0000-4000-8000-000000000003"
	endedContest   = "d1600000-0000-4000-8000-000000000004"
	hiddenContest  = "d1600000-0000-4000-8000-000000000005"
	missingContest = "d1600000-0000-4000-8000-0000000000ff"
)

// capacityFixture is the Discord fixture with a pool of 5 hosts recorded just now and the contest 年越し, from
// 12/30 0:00 to 1/3 0:00 JST, 2099 to 2100, with the given number of participants. The fixture's own contest is gone.
func capacityFixture(t *testing.T, participants int) (featuredTest, discordTest) {
	t.Helper()
	f, d := newDiscordFixture(t)
	f.exec(`DELETE FROM contests WHERE id=$1`, malloryContest)
	f.exec(`INSERT INTO judge_pool_status(judging_hosts,pool_hosts,target_hosts,min_participants,default_hosts,observed_at) VALUES (3,5,3,5,3,now())`)
	f.exec(`INSERT INTO user_profiles(owner_id,handle) SELECT 'p'||n,'participant'||n FROM generate_series(1,12) n`)
	addCapacityContest(f, newYearContest, "年越し", "2099-12-29T15:00:00Z", "2100-01-02T15:00:00Z", participants)
	return f, d
}

func addCapacityContest(f featuredTest, id, title, start, end string, participants int) {
	f.t.Helper()
	f.exec(`INSERT INTO contests(id,owner_id,title,description,starts_at,ends_at) VALUES ($1,'mallory',$2,'',$3::timestamptz,$4::timestamptz)`, id, title, start, end)
	f.exec(`INSERT INTO contest_participants(contest_id,owner_id) SELECT $1,'p'||n FROM generate_series(1,$2::int) n`, id, participants)
}

func capacityCommand(sub string, options ...map[string]any) map[string]any {
	return slashCommand("capacity", map[string]any{"name": sub, "type": 1, "options": options})
}

func capacitySet(contest string, max int, min ...int) map[string]any {
	options := []map[string]any{commandOption("contest", 3, contest), commandOption("max", 4, max)}
	if len(min) > 0 {
		options = append(options, commandOption("min", 4, min[0]))
	}
	return capacityCommand("set", options...)
}

func capacityClear(contest string) map[string]any {
	return capacityCommand("clear", commandOption("contest", 3, contest))
}

func TestCapacitySetReplies(t *testing.T) {
	_, d := capacityFixture(t, 0)
	d.say(capacitySet("https://www.share-oj.net/contests/"+newYearContest, 5, 2), 4,
		"`年越し`（12/30 0:00〜1/3 0:00）を「5台→最小2台」にしました（前は設定なし）。12/29 23:30 から台を増やします。")
	d.say(capacitySet(newYearContest, 5), 4,
		"`年越し`（12/30 0:00〜1/3 0:00）を「5台で一定」にしました（前は「5台→最小2台」）。12/29 23:30 から台を増やします。")
}

func TestCapacitySetWithOneHostSaysNoHostsStart(t *testing.T) {
	_, d := capacityFixture(t, 0)
	d.say(capacitySet(newYearContest, 1), 4, "`年越し`（12/30 0:00〜1/3 0:00）を「1台で一定」にしました（前は設定なし）。台は増やしません。")
}

func TestCapacitySetSaysWhenTheWindowIsOpen(t *testing.T) {
	f, d := capacityFixture(t, 0)
	start := time.Now().Add(-10 * time.Minute).Truncate(time.Minute)
	end := start.Add(3 * time.Hour)
	f.exec(`UPDATE contests SET starts_at=$2, ends_at=$3 WHERE id=$1`, newYearContest, start, end)
	d.say(capacitySet(newYearContest, 4), 4, fmt.Sprintf("`年越し`（%s〜%s）を「4台で一定」にしました（前は設定なし）。1分以内に反映します。", discordWhen(start), discordWhen(end)))
}

func TestCapacitySetRefusals(t *testing.T) {
	f, d := capacityFixture(t, 0)
	addCapacityContest(f, endedContest, "終了", "2000-01-01T00:00:00Z", "2000-01-02T00:00:00Z", 0)
	addCapacityContest(f, hiddenContest, "隠し", "2099-12-29T15:00:00Z", "2100-01-02T15:00:00Z", 0)
	f.exec(`UPDATE contests SET hidden_at=now() WHERE id=$1`, hiddenContest)
	for _, c := range []struct {
		command map[string]any
		reply   string
	}{
		{capacitySet("https://www.share-oj.net/problems/"+newYearContest, 3), "コンテストのURLかIDを指定してください。"},
		{capacitySet("not an id", 3), "コンテストのURLかIDを指定してください。"},
		{capacitySet(missingContest, 3), "コンテストが見つかりません。"},
		{capacitySet(hiddenContest, 3), "隠したコンテストには設定できません。"},
		{capacitySet(endedContest, 3), "終わったコンテストには設定できません。"},
		{capacitySet(newYearContest, 3, 4), "min は max 以下にしてください。"},
		{capacitySet(newYearContest, 6), "いまの台は5台までです。"},
	} {
		d.say(c.command, 4, c.reply)
	}
	holds(f, "nothing saved", `SELECT NOT EXISTS(SELECT 1 FROM contest_capacity_plans)`)
}

func TestCapacityClearReplies(t *testing.T) {
	_, d := capacityFixture(t, 0)
	d.say(capacityClear(newYearContest), 4, "`年越し` には設定がありません。")
	d.say(capacityClear(missingContest), 4, "コンテストが見つかりません。")
	d.say(capacityClear("nope"), 4, "コンテストのURLかIDを指定してください。")
	d.say(capacitySet(newYearContest, 5), 4, "`年越し`（12/30 0:00〜1/3 0:00）を「5台で一定」にしました（前は設定なし）。12/29 23:30 から台を増やします。")
	d.say(capacityClear(newYearContest), 4, "`年越し` の設定を消しました（前は「5台で一定」）。参加登録が5人未満なので、台を増やしません。")
}

func TestCapacityClearSaysTheAutomaticRule(t *testing.T) {
	f, d := capacityFixture(t, 6)
	f.exec(`INSERT INTO contest_capacity_plans(contest_id,max_hosts) VALUES ($1,4)`, newYearContest)
	d.say(capacityClear(newYearContest), 4, "`年越し` の設定を消しました（前は「4台で一定」）。参加登録 6人なので、自動で最初の3時間を3台にします。")
}

func TestCapacityClearAndListAfterTheFirstThreeHours(t *testing.T) {
	f, d := capacityFixture(t, 0)
	start := time.Now().Add(-4 * time.Hour).Truncate(time.Minute)
	end := start.Add(4 * 24 * time.Hour)
	addCapacityContest(f, secondContest, "二日目", start.Format(time.RFC3339), end.Format(time.RFC3339), 6)
	addCapacityContest(f, endedContest, "終了", "2000-01-01T00:00:00Z", "2000-01-02T00:00:00Z", 6)
	f.exec(`INSERT INTO contest_capacity_plans(contest_id,max_hosts) VALUES ($1,4),($2,3)`, secondContest, endedContest)
	d.say(capacityClear(secondContest), 4, "`二日目` の設定を消しました（前は「4台で一定」）。最初の3時間を過ぎているので、自動では台を増やしません。")
	d.say(capacityClear(endedContest), 4, "`終了` の設定を消しました（前は「3台で一定」）。最初の3時間を過ぎているので、自動では台を増やしません。")
	want := strings.Join([]string{
		fmt.Sprintf("- `二日目` %s〜%s　参加登録 6人　設定なし（最初の3時間を過ぎたので増やさない）", discordWhen(start), discordWhen(end)),
		"いま採点できる台: 3台 / 全5台（目標 3台）",
	}, "\n")
	d.say(capacityCommand("list"), 4, want)
}

func TestCapacityListReplies(t *testing.T) {
	f, d := capacityFixture(t, 2)
	now := time.Now().Truncate(time.Minute)
	second, few := now.Add(48*time.Hour), now.Add(72*time.Hour)
	addCapacityContest(f, secondContest, "二番", second.Format(time.RFC3339), second.Add(2*time.Hour).Format(time.RFC3339), 6)
	addCapacityContest(f, fewContest, "少数", few.Format(time.RFC3339), few.Add(2*time.Hour).Format(time.RFC3339), 1)
	d.say(capacitySet(newYearContest, 5, 2), 4, "`年越し`（12/30 0:00〜1/3 0:00）を「5台→最小2台」にしました（前は設定なし）。12/29 23:30 から台を増やします。")
	want := strings.Join([]string{
		fmt.Sprintf("- `二番` %s〜%s　参加登録 6人　設定なし（自動：3台、最初の3時間）", discordWhen(second), discordWhen(second.Add(2*time.Hour))),
		fmt.Sprintf("- `少数` %s〜%s　参加登録 1人　設定なし（参加登録が5人未満なので増やさない）", discordWhen(few), discordWhen(few.Add(2*time.Hour))),
		"- `年越し` 12/30 0:00〜1/3 0:00　参加登録 2人　5台→最小2台",
		"いま採点できる台: 3台 / 全5台（目標 3台）",
	}, "\n")
	d.say(capacityCommand("list"), 4, want)
	f.exec(`UPDATE judge_pool_status SET observed_at=now()-interval '10 minutes'`)
	f.exec(`DELETE FROM contests`)
	d.say(capacityCommand("list"), 4, "終わっていないコンテストはありません。\n台の数は分かりません。")
}

func TestCapacityListFitsOneMessage(t *testing.T) {
	f, d := capacityFixture(t, 0)
	title := "`@everyone" + strings.Repeat("あ", 200)
	for i := range 12 {
		id := fmt.Sprintf("d1600000-0000-4000-8000-0000000001%02d", i)
		addCapacityContest(f, id, title, "2099-12-29T15:00:00Z", "2100-01-02T15:00:00Z", 0)
		f.exec(`INSERT INTO contest_capacity_plans(contest_id,max_hosts) VALUES ($1,3)`, id)
	}
	w := d.send(capacityCommand("list"))
	a := discordAnswer{}
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	content := a.Data.Content
	if n := utf8.RuneCountInString(content); n > 2000 {
		t.Fatalf("%d characters", n)
	}
	// The store returns 10 of the 12 contests, and says 2 are left.
	if !strings.Contains(content, "ほか 2 件") {
		t.Fatalf("no rest: %s", content)
	}
	if m := a.Data.AllowedMentions; m == nil || m.Parse == nil || len(m.Parse) != 0 {
		t.Fatalf("mentions allowed: %s", w.Body.String())
	}
	for _, line := range strings.Split(content, "\n") {
		if strings.Contains(line, "@everyone") && !strings.HasPrefix(line, "- `'@everyone") {
			t.Fatalf("@everyone outside code: %s", line)
		}
	}
}

func TestCapacityListStopsBeforeTheLimit(t *testing.T) {
	var contests []capacity.Contest
	for range 6 {
		contests = append(contests, capacity.Contest{Title: "題名", StartsAt: time.Unix(0, 0), EndsAt: time.Unix(3600, 0), Plan: &capacity.Plan{Max: 3}})
	}
	status := capacity.PoolStatus{Known: true, Judging: 1, Pool: 5, Target: 3}
	got := capacityListContent(contests, 2, status, 150)
	if n := utf8.RuneCountInString(got); n > 150 || !strings.Contains(got, "ほか 6 件") || !strings.HasSuffix(got, "いま採点できる台: 1台 / 全5台（目標 3台）") {
		t.Fatalf("%d: %s", n, got)
	}
}

func TestCapacityNeedsTheOperatorAndTheStore(t *testing.T) {
	f, d := capacityFixture(t, 0)
	stranger := capacitySet(newYearContest, 3)
	stranger["member"] = map[string]any{"user": map[string]any{"id": "999999999999999999"}}
	d.notice(stranger, "権限がありません。")
	holds(f, "nothing saved", `SELECT NOT EXISTS(SELECT 1 FROM contest_capacity_plans)`)
	// Without the store, and for a command that names no subcommand or lacks a required option, nothing runs.
	bare := newDiscordTest(t, &moderation.Store{}, nil)
	bare.notice(capacitySet(newYearContest, 3), "知らない操作です。")
	d.notice(slashCommand("capacity"), "知らない操作です。")
	d.notice(capacityCommand("set", commandOption("contest", 3, newYearContest)), "知らない操作です。")
	d.notice(capacityCommand("clear"), "知らない操作です。")
	d.notice(capacityCommand("other"), "知らない操作です。")
}
