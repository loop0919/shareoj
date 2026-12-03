package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"judge/api/internal/capacity"
	"judge/api/internal/moderation"
)

// Made-up IDs of the operator's Discord server and account.
const (
	discordGuild = "111111111111111111"
	discordUser  = "222222222222222222"
)

// The fixture's work: mallory's two published problems, published post and contest, and the published problem of
// dave, who deleted his account.
const (
	malloryProblem = "d1500000-0000-4000-8000-000000000001"
	malloryOther   = "d1500000-0000-4000-8000-000000000002"
	malloryPost    = "d1500000-0000-4000-8000-000000000003"
	malloryContest = "d1500000-0000-4000-8000-000000000004"
	daveProblem    = "d1500000-0000-4000-8000-000000000005"
)

const failedReply = "失敗しました。もう一度実行してください。"

// discordTest sends interactions, signed with a key of its own, to an API that takes the operator's commands.
type discordTest struct {
	t   *testing.T
	key ed25519.PrivateKey
	h   http.Handler
}

// with is the same sender, reporting to t.
func (d discordTest) with(t *testing.T) discordTest {
	d.t = t
	return d
}

func newDiscordTest(t *testing.T, store *moderation.Store, plans *capacity.Store) discordTest {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return discordTest{t: t, key: private, h: newHandler(AuthConfig{}, handlerDependencies{Moderation: store, Capacity: plans, DiscordPublicKey: public, DiscordGuild: discordGuild, DiscordUser: discordUser})}
}

// newDiscordFixture seeds, besides newFeaturedTest's accounts, mallory with the work above, 3 submissions and a
// registration at 2026-11-29 12:34 JST; dave, deleted, registered at 2026-01-03 00:00 JST; and the operator op.
func newDiscordFixture(t *testing.T) (featuredTest, discordTest) {
	t.Helper()
	f := newFeaturedTest(t)
	f.exec(`INSERT INTO user_profiles(owner_id,handle,created_at) VALUES('mallory','mallory','2026-11-29T03:34:56Z'),('op','operator',now())`)
	f.exec(`INSERT INTO user_profiles(owner_id,handle,deleted_at,created_at) VALUES('dave','deleted_0a1b2c3d4e5',now(),'2026-01-02T15:00:00Z')`)
	for _, p := range []struct{ id, owner string }{{malloryProblem, "mallory"}, {malloryOther, "mallory"}, {daveProblem, "dave"}} {
		f.exec(`INSERT INTO problem_drafts(id,owner_id,draft) VALUES($1,$2,jsonb_build_object('title','Discord'))`, p.id, p.owner)
	}
	f.exec(`UPDATE problem_drafts SET published_draft=draft,published_version=1,published_at=now() WHERE id=ANY($1::uuid[])`, []string{malloryProblem, malloryOther, daveProblem})
	f.exec(`INSERT INTO blog_posts(id,owner_id,title,markdown,published_title,published_markdown,published_version,published_at) VALUES($1,'mallory','Post','Body','Post','Body',1,now())`, malloryPost)
	f.exec(`INSERT INTO contests(id,owner_id,title,description,starts_at,ends_at) VALUES($1,'mallory','Contest','',now()+interval '1 day',now()+interval '2 days')`, malloryContest)
	for range 3 {
		f.exec(`INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job) VALUES($1,'mallory',$2,1,'Discord','cpp17','x','{}')`, newSubmissionID(), malloryProblem)
	}
	return f, newDiscordTest(t, &moderation.Store{Pool: f.store.Pool(), Operators: map[string]bool{"op": true}}, &capacity.Store{Pool: f.store.Pool()})
}

// post sends the body with the headers as given; an empty signature leaves its header out.
func (d discordTest) post(body []byte, signature, timestamp string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/discord/interactions", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if signature != "" {
		r.Header.Set("X-Signature-Ed25519", signature)
	}
	r.Header.Set("X-Signature-Timestamp", timestamp)
	w := httptest.NewRecorder()
	d.h.ServeHTTP(w, r)
	return w
}

// sign signs the timestamp and the body, as Discord does.
func (d discordTest) sign(body []byte, timestamp string) string {
	return hex.EncodeToString(ed25519.Sign(d.key, append([]byte(timestamp), body...)))
}

// send signs and sends the interaction: raw bytes, or a value it encodes as JSON.
func (d discordTest) send(interaction any) *httptest.ResponseRecorder {
	body, ok := interaction.([]byte)
	if !ok {
		body, _ = json.Marshal(interaction)
	}
	const timestamp = "1764420000"
	return d.post(body, d.sign(body, timestamp), timestamp)
}

type discordAnswer struct {
	body string
	Type int `json:"type"`
	Data struct {
		Content    string `json:"content"`
		Flags      int    `json:"flags"`
		Components *[]struct {
			Type       int `json:"type"`
			Components []struct {
				Type     int    `json:"type"`
				Style    int    `json:"style"`
				Label    string `json:"label"`
				CustomID string `json:"custom_id"`
			} `json:"components"`
		} `json:"components"`
		AllowedMentions *struct {
			Parse []string `json:"parse"`
		} `json:"allowed_mentions"`
	} `json:"data"`
}

// answer sends the interaction and fails unless the answer is a message of the kind that says content with no
// mention allowed. An update must remove the buttons of the message it replaces.
func (d discordTest) answer(interaction any, kind int, content string) discordAnswer {
	d.t.Helper()
	w := d.send(interaction)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
		d.t.Fatalf("%v: %d %q %s", interaction, w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	a := discordAnswer{body: w.Body.String()}
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		d.t.Fatal(err)
	}
	if a.Type != kind || a.Data.Content != content {
		d.t.Fatalf("%v: type %d %q, want type %d %q", interaction, a.Type, a.Data.Content, kind, content)
	}
	if m := a.Data.AllowedMentions; m == nil || m.Parse == nil || len(m.Parse) != 0 {
		d.t.Fatalf("%v: mentions allowed: %s", interaction, w.Body.String())
	}
	if kind == 7 && (a.Data.Components == nil || len(*a.Data.Components) != 0) {
		d.t.Fatalf("%v: update keeps the buttons: %s", interaction, w.Body.String())
	}
	return a
}

// say fails unless the answer is a message everyone in the channel sees, without buttons.
func (d discordTest) say(interaction any, kind int, content string) {
	d.t.Helper()
	a := d.answer(interaction, kind, content)
	if a.Data.Flags != 0 || (a.Data.Components != nil && len(*a.Data.Components) != 0) {
		d.t.Fatalf("%v: %s", interaction, a.body)
	}
}

// notice fails unless the answer is a new message only its sender sees, without buttons.
func (d discordTest) notice(interaction any, content string) {
	d.t.Helper()
	a := d.answer(interaction, 4, content)
	if a.Data.Flags != 64 || (a.Data.Components != nil && len(*a.Data.Components) != 0) {
		d.t.Fatalf("%v: %s", interaction, a.body)
	}
}

// confirm fails unless the answer asks, for everyone in the channel to see, whether to suspend the owner.
func (d discordTest) confirm(interaction any, content, owner string) {
	d.t.Helper()
	a := d.answer(interaction, 4, content)
	if a.Data.Flags != 0 || a.Data.Components == nil || len(*a.Data.Components) != 1 {
		d.t.Fatalf("%v: %s", interaction, a.body)
	}
	row := (*a.Data.Components)[0]
	type button struct {
		Type, Style     int
		Label, CustomID string
	}
	var got []button
	for _, b := range row.Components {
		got = append(got, button{b.Type, b.Style, b.Label, b.CustomID})
	}
	want := []button{{2, 4, "停止する", "suspend:" + owner}, {2, 2, "やめる", "cancel"}}
	if row.Type != 1 || fmt.Sprint(got) != fmt.Sprint(want) {
		d.t.Fatalf("%v: row type %d, buttons %v", interaction, row.Type, got)
	}
}

// operatorMember is the operator as a member of the operator's server.
var operatorMember = map[string]any{"user": map[string]any{"id": discordUser}}

// slashCommand is the command as the operator runs it in the operator's server.
func slashCommand(name string, options ...map[string]any) map[string]any {
	return map[string]any{"type": 2, "guild_id": discordGuild, "member": operatorMember, "data": map[string]any{"name": name, "options": options}}
}

func commandOption(name string, kind int, value any) map[string]any {
	return map[string]any{"name": name, "type": kind, "value": value}
}

func banCommand(target string) map[string]any {
	return slashCommand("ban", commandOption("target", 3, target))
}

func unbanCommand(number int64) map[string]any {
	return slashCommand("unban", commandOption("number", 4, number))
}

// buttonPress is the operator pressing the button in the operator's server.
func buttonPress(id string) map[string]any {
	return map[string]any{"type": 3, "guild_id": discordGuild, "member": operatorMember, "data": map[string]any{"component_type": 2, "custom_id": id}}
}

// holds fails the test unless the query returns true.
func holds(f featuredTest, what, query string, args ...any) {
	f.t.Helper()
	var ok bool
	if err := f.store.Pool().QueryRow(context.Background(), query, args...).Scan(&ok); err != nil {
		f.t.Fatalf("%s: %v", what, err)
	}
	if !ok {
		f.t.Fatalf("%s does not hold", what)
	}
}

// malloryUntouched fails unless mallory has never been suspended and keeps her handle and her public work.
func malloryUntouched(f featuredTest) {
	f.t.Helper()
	holds(f, "mallory untouched", `SELECT NOT EXISTS(SELECT 1 FROM account_suspensions WHERE owner_id='mallory')
 AND (SELECT handle FROM user_profiles WHERE owner_id='mallory')='mallory'
 AND (SELECT count(*) FROM problem_drafts WHERE owner_id='mallory' AND published_draft IS NOT NULL)=2
 AND (SELECT count(*) FROM blog_posts WHERE owner_id='mallory' AND published_title IS NOT NULL)=1
 AND (SELECT count(*) FROM contests WHERE owner_id='mallory' AND hidden_at IS NULL)=1`)
}

// noSuspension fails unless nobody has been suspended.
func noSuspension(f featuredTest) {
	f.t.Helper()
	holds(f, "no suspension", `SELECT NOT EXISTS(SELECT 1 FROM account_suspensions)`)
	malloryUntouched(f)
}

// latestSuspension is the number of the owner's latest suspension.
func latestSuspension(f featuredTest, owner string) int64 {
	f.t.Helper()
	var number int64
	if err := f.store.Pool().QueryRow(context.Background(), `SELECT max(number) FROM account_suspensions WHERE owner_id=$1`, owner).Scan(&number); err != nil {
		f.t.Fatal(err)
	}
	return number
}

func TestDiscordPing(t *testing.T) {
	// Without a pool, any use of the database panics: a ping is answered before it.
	d := newDiscordTest(t, &moderation.Store{}, nil)
	w := d.send([]byte(`{"type":1}`))
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" || strings.TrimSpace(w.Body.String()) != `{"type":1}` {
		t.Fatalf("%d %q %s", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
}

func TestDiscordBadSignature(t *testing.T) {
	d := newDiscordTest(t, &moderation.Store{}, nil)
	_, other, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"type":1}`)
	const timestamp = "1764420000"
	signature := d.sign(body, timestamp)
	for name, w := range map[string]*httptest.ResponseRecorder{
		"no signature":             d.post(body, "", timestamp),
		"not hex":                  d.post(body, "zz"+signature[2:], timestamp),
		"short":                    d.post(body, signature[:126], timestamp),
		"other key":                d.post(body, discordTest{key: other}.sign(body, timestamp), timestamp),
		"changed body":             d.post([]byte(`{"type":2}`), signature, timestamp),
		"changed timestamp":        d.post(body, signature, "1764420001"),
		"signed without timestamp": d.post(body, d.sign(body, ""), timestamp),
	} {
		if w.Code != 401 || w.Body.Len() != 0 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
}

func TestDiscordNotConfigured(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	d := discordTest{t: t, key: private}
	store := &moderation.Store{}
	for name, deps := range map[string]handlerDependencies{
		"no key":      {Moderation: store, DiscordGuild: discordGuild, DiscordUser: discordUser},
		"short key":   {Moderation: store, DiscordPublicKey: public[:31], DiscordGuild: discordGuild, DiscordUser: discordUser},
		"no server":   {Moderation: store, DiscordPublicKey: public, DiscordUser: discordUser},
		"no user":     {Moderation: store, DiscordPublicKey: public, DiscordGuild: discordGuild},
		"no database": {DiscordPublicKey: public, DiscordGuild: discordGuild, DiscordUser: discordUser},
	} {
		d.h = newHandler(AuthConfig{}, deps)
		if w := d.send([]byte(`{"type":1}`)); w.Code != 404 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	// The environment's key counts only as 64 hexadecimal digits. The pool is never used, so it needs no server.
	key := hex.EncodeToString(public)
	for _, tc := range []struct {
		key, database string
		want          int
	}{
		{key, "postgresql://openoj@127.0.0.1:1/none?sslmode=disable", 200},
		{key, "", 404},
		{"", "postgresql://openoj@127.0.0.1:1/none?sslmode=disable", 404},
		{key[:63], "postgresql://openoj@127.0.0.1:1/none?sslmode=disable", 404},
		{key + "00", "postgresql://openoj@127.0.0.1:1/none?sslmode=disable", 404},
		{strings.Repeat("z", 64), "postgresql://openoj@127.0.0.1:1/none?sslmode=disable", 404},
	} {
		env := map[string]string{"DATABASE_URL": tc.database, "DISCORD_PUBLIC_KEY": tc.key, "DISCORD_GUILD_ID": discordGuild, "DISCORD_USER_ID": discordUser}
		h, err := NewConfiguredHandler(func(name string) string { return env[name] })
		if err != nil {
			t.Fatal(err)
		}
		d.h = h
		w := d.send([]byte(`{"type":1}`))
		_ = h.(io.Closer).Close()
		if w.Code != tc.want {
			t.Errorf("key %q, database %q: %d %s", tc.key, tc.database, w.Code, w.Body.String())
		}
	}
}

func TestDiscordDenied(t *testing.T) {
	f, d := newDiscordFixture(t)
	carol, err := (&moderation.Store{Pool: f.store.Pool()}).Suspend(context.Background(), "carol")
	if err != nil {
		t.Fatal(err)
	}
	for operation, interaction := range map[string]func() map[string]any{
		"ban":    func() map[string]any { return banCommand("mallory") },
		"button": func() map[string]any { return buttonPress("suspend:mallory") },
		"unban":  func() map[string]any { return unbanCommand(carol.Number) },
	} {
		for sender, change := range map[string]func(map[string]any){
			"other server": func(i map[string]any) { i["guild_id"] = "333333333333333333" },
			"no server":    func(i map[string]any) { delete(i, "guild_id") },
			"other user": func(i map[string]any) {
				i["member"] = map[string]any{"user": map[string]any{"id": "444444444444444444"}}
			},
			// A direct message names its sender in user, not member.
			"direct message": func(i map[string]any) {
				delete(i, "guild_id")
				delete(i, "member")
				i["user"] = map[string]any{"id": discordUser}
			},
			"user without member": func(i map[string]any) {
				delete(i, "member")
				i["user"] = map[string]any{"id": discordUser}
			},
		} {
			i := interaction()
			change(i)
			t.Run(operation+" from "+sender, func(t *testing.T) { d.with(t).notice(i, "権限がありません。") })
		}
	}
	malloryUntouched(f)
	holds(f, "only carol's suspension, in force", `SELECT count(*)=1 AND bool_and(owner_id='carol' AND lifted_at IS NULL) FROM account_suspensions`)
}

func TestDiscordBanFlow(t *testing.T) {
	f, d := newDiscordFixture(t)
	const confirmation = "`mallory` を停止しますか？\n登録: 2026-11-29 12:34 JST\n公開中: 問題 2、記事 1、コンテスト 1\n提出: 3"
	d.confirm(banCommand("mallory"), confirmation, "mallory")
	d.say(buttonPress("cancel"), 7, "やめました。")
	noSuspension(f)
	d.say(buttonPress("suspend:mallory"), 7, "#1 `mallory` を停止しました。問題 2、記事 1、コンテスト 1 を非公開にしました。取り消すには `/unban number:1`")
	holds(f, "mallory suspended", `SELECT EXISTS(SELECT 1 FROM account_suspensions WHERE number=1 AND owner_id='mallory' AND lifted_at IS NULL)
 AND (SELECT handle LIKE 'deleted\_%' FROM user_profiles WHERE owner_id='mallory')
 AND NOT EXISTS(SELECT 1 FROM problem_drafts WHERE owner_id='mallory' AND published_draft IS NOT NULL)`)
	const already = "`mallory` はすでに停止しています（#1）。取り消すには `/unban number:1`"
	d.say(banCommand("mallory"), 4, already)
	// A button left on an older confirmation sweeps again and reports the same suspension.
	d.say(buttonPress("suspend:mallory"), 7, already)
	holds(f, "one suspension", `SELECT count(*)=1 FROM account_suspensions`)

	// Running /ban again, or pressing the old button, takes down what became public since, without asking.
	const swept = "`mallory` はすでに停止しています（#1）。追加で問題 1、記事 0、コンテスト 0 を非公開にしました。取り消すには `/unban number:1`"
	publishAgain := func() {
		f.exec(`UPDATE problem_drafts SET published_draft=draft,published_version=1,published_at=now() WHERE id=$1`, malloryProblem)
	}
	unpublished := func() {
		t.Helper()
		holds(f, "mallory's problem unpublished", `SELECT published_draft IS NULL FROM problem_drafts WHERE id=$1`, malloryProblem)
	}
	publishAgain()
	d.say(banCommand("mallory"), 4, swept)
	unpublished()
	d.say(banCommand("mallory"), 4, already)
	publishAgain()
	d.say(buttonPress("suspend:mallory"), 7, swept)
	unpublished()
	d.say(buttonPress("suspend:mallory"), 7, already)
	holds(f, "still one suspension", `SELECT count(*)=1 AND bool_and(lifted_at IS NULL) FROM account_suspensions`)
}

func TestDiscordBanByURL(t *testing.T) {
	_, d := newDiscordFixture(t)
	const confirmation = "`mallory` を停止しますか？\n登録: 2026-11-29 12:34 JST\n公開中: 問題 2、記事 1、コンテスト 1\n提出: 3"
	for _, target := range []string{
		"https://judge.example/problems/" + malloryOther,
		"https://judge.example/blog/" + malloryPost,
		"https://judge.example/contests/" + malloryContest,
		"https://judge.example/users/mallory",
	} {
		d.confirm(banCommand(target), confirmation, "mallory")
	}
}

func TestDiscordBanDeletedAccount(t *testing.T) {
	f, d := newDiscordFixture(t)
	d.confirm(banCommand("https://judge.example/problems/"+daveProblem), "退会したユーザー を停止しますか？\n登録: 2026-01-03 00:00 JST\n公開中: 問題 1、記事 0、コンテスト 0\n提出: 0", "dave")
	d.say(buttonPress("suspend:dave"), 7, "#1 退会したユーザー を停止しました。問題 1、記事 0、コンテスト 0 を非公開にしました。取り消すには `/unban number:1`")
	d.say(banCommand("https://judge.example/problems/"+daveProblem), 4, "退会したユーザー はすでに停止しています（#1）。取り消すには `/unban number:1`")
	d.say(unbanCommand(1), 4, "#1 退会したユーザー の停止を取り消しました。コンテスト 0 を戻しました。問題と記事は非公開のままです。")
	holds(f, "dave's suspension lifted", `SELECT lifted_at IS NOT NULL FROM account_suspensions WHERE number=1 AND owner_id='dave'`)
	malloryUntouched(f)
}

// A handle with underscores, which Discord reads as emphasis, is shown as code in every reply that names it.
func TestDiscordHandleAsCode(t *testing.T) {
	f, d := newDiscordFixture(t)
	f.exec(`INSERT INTO user_profiles(owner_id,handle,created_at) VALUES('under','a__b__c','2026-11-29T03:34:56Z')`)
	d.confirm(banCommand("a__b__c"), "`a__b__c` を停止しますか？\n登録: 2026-11-29 12:34 JST\n公開中: 問題 0、記事 0、コンテスト 0\n提出: 0", "under")
	d.say(buttonPress("suspend:under"), 7, "#1 `a__b__c` を停止しました。問題 0、記事 0、コンテスト 0 を非公開にしました。取り消すには `/unban number:1`")
	d.say(banCommand("a__b__c"), 4, "`a__b__c` はすでに停止しています（#1）。取り消すには `/unban number:1`")
	f.exec(`UPDATE user_profiles SET handle='a__b__c' WHERE owner_id='carol'`)
	d.say(unbanCommand(1), 4, "#1 を取り消せません。元のユーザーID `a__b__c` がほかの人に使われています。")
	f.exec(`UPDATE user_profiles SET handle='carol' WHERE owner_id='carol'`)
	d.say(unbanCommand(1), 4, "#1 `a__b__c` の停止を取り消しました。コンテスト 0 を戻しました。問題と記事は非公開のままです。")
}

func TestDiscordOperator(t *testing.T) {
	f, d := newDiscordFixture(t)
	d.say(banCommand("operator"), 4, "運営者は停止できません。")
	d.say(buttonPress("suspend:op"), 7, "運営者は停止できません。")
	noSuspension(f)
	holds(f, "operator untouched", `SELECT handle='operator' FROM user_profiles WHERE owner_id='op'`)
}

func TestDiscordNotFound(t *testing.T) {
	f, d := newDiscordFixture(t)
	// A submission's page names neither the problem's author nor the contest's owner.
	for _, target := range []string{"nobody", "deleted_0a1b2c3d4e5", "https://judge.example/problems/d1500000-0000-4000-8000-0000000000ff", "not a target at all",
		"https://judge.example/problems/" + malloryProblem + "/submissions/d1500000-0000-4000-8000-0000000000aa",
		"https://judge.example/contests/" + malloryContest + "/submissions/d1500000-0000-4000-8000-0000000000aa",
		"https://judge.example/contests/" + malloryContest + "/my-submissions/d1500000-0000-4000-8000-0000000000aa"} {
		d.say(banCommand(target), 4, "対象が見つかりません。")
	}
	noSuspension(f)
}

func TestDiscordUnbanFlow(t *testing.T) {
	f, d := newDiscordFixture(t)
	d.say(buttonPress("suspend:mallory"), 7, "#1 `mallory` を停止しました。問題 2、記事 1、コンテスト 1 を非公開にしました。取り消すには `/unban number:1`")
	d.say(unbanCommand(1), 4, "#1 `mallory` の停止を取り消しました。コンテスト 1 を戻しました。問題と記事は非公開のままです。")
	holds(f, "mallory back", `SELECT handle='mallory' FROM user_profiles WHERE owner_id='mallory'`)
	holds(f, "contest back", `SELECT hidden_at IS NULL FROM contests WHERE id=$1`, malloryContest)
	d.say(unbanCommand(1), 4, "#1 はすでに取り消しています。")
	d.say(unbanCommand(99), 4, "#99 は見つかりません。")

	d.say(buttonPress("suspend:bob"), 7, "#2 `bob` を停止しました。問題 0、記事 0、コンテスト 0 を非公開にしました。取り消すには `/unban number:2`")
	if n := latestSuspension(f, "bob"); n != 2 {
		t.Fatalf("bob's suspension is #%d", n)
	}
	f.exec(`UPDATE user_profiles SET handle='bob' WHERE owner_id='carol'`)
	d.say(unbanCommand(2), 4, "#2 を取り消せません。元のユーザーID `bob` がほかの人に使われています。")
	holds(f, "bob still suspended", `SELECT lifted_at IS NULL FROM account_suspensions WHERE number=2`)
}

// Interactions that Discord would not send as the commands are registered are refused without touching anything.
func TestDiscordMalformed(t *testing.T) {
	f, d := newDiscordFixture(t)
	for _, body := range []string{`not json`, `[1]`, `{"type":"2"}`, `{"type":2,"guild_id":111}`} {
		if w := d.send([]byte(body)); w.Code != 400 || w.Body.Len() != 0 {
			t.Errorf("%s: %d %s", body, w.Code, w.Body.String())
		}
	}
	noData := slashCommand("ban")
	delete(noData, "data")
	noOptions := slashCommand("ban")
	noOptions["data"] = map[string]any{"name": "ban"}
	modal := buttonPress("suspend:mallory")
	modal["type"] = 5
	for name, interaction := range map[string]any{
		"command without data":  noData,
		"ban without options":   noOptions,
		"ban with a number":     slashCommand("ban", commandOption("target", 4, 12)),
		"ban with other option": slashCommand("ban", commandOption("user", 3, "mallory")),
		"unban with text":       slashCommand("unban", commandOption("number", 3, "1")),
		"unban with zero":       slashCommand("unban", commandOption("number", 4, 0)),
		"unban with a fraction": slashCommand("unban", commandOption("number", 4, 1.5)),
		"unban without options": slashCommand("unban"),
		"unknown command":       slashCommand("kick", commandOption("target", 3, "mallory")),
		"unknown button":        buttonPress("delete:mallory"),
		"button without owner":  buttonPress("suspend:"),
		"button without id":     buttonPress(""),
		"modal submission":      modal,
	} {
		t.Run(name, func(t *testing.T) { d.with(t).notice(interaction, "知らない操作です。") })
	}
	d.say(buttonPress("suspend:ghost"), 7, "対象が見つかりません。")
	big := []byte(`{"type":2,"guild_id":"` + discordGuild + `","member":{"user":{"id":"` + discordUser + `"}},"data":{"name":"ban","options":[{"name":"target","type":3,"value":"mallory"}]},"padding":"` + strings.Repeat("x", 17<<10) + `"}`)
	if w := d.send(big); w.Code != 413 || w.Body.Len() != 0 {
		t.Errorf("17 KiB: %d %s", w.Code, w.Body.String())
	}
	noSuspension(f)
}

// A database that fails answers each operation with a request to run it again.
func TestDiscordFailure(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgresql://openoj@127.0.0.1:1/none?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	d := newDiscordTest(t, &moderation.Store{Pool: pool, Operators: map[string]bool{}}, nil)
	d.say(banCommand("mallory"), 4, failedReply)
	d.say(buttonPress("suspend:mallory"), 7, failedReply)
	d.say(unbanCommand(1), 4, failedReply)
}
