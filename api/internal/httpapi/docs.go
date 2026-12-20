package httpapi

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"judge/api/internal/contests"
	"judge/api/internal/posts"
	"judge/api/internal/problems"
	"judge/api/internal/profiles"
	"judge/api/internal/submissions"
	"judge/api/internal/tags"
)

// Aliases keep the original response types available beside route-local handlers.
type (
	statisticsResponse          = profiles.Statistics
	rankingResponse             = profiles.Ranking
	publicProblemResponse       = problems.PublicProblem
	publicProblemPage           = countedCursorResponse[problems.PublicProblem]
	publicPostResponse          = posts.Post
	publicPostPage              = cursorResponse[posts.Post]
	publicEditorialList         = itemsResponse[posts.Editorial]
	publicTagList               = itemsResponse[tags.Tag]
	publicContestResponse       = contests.Contest
	publicContestPage           = offsetResponse[contests.Contest]
	publicScheduledContests     = itemsResponse[contests.ScheduledContest]
	publicContestProblem        = contests.ContestProblem
	publicStandingsResponse     = []contests.Standing
	publicEmbedResponse         = submissions.Embed
	publicSubmissionResponse    = submissions.Submission
	publicSubmissionPage        = submissions.ContestSubmissionList
	publicContestSubmissionPage = submissions.CountedSubmissionList
)

// These envelopes are used by both the handlers and the schema generator.
type itemsResponse[T any] struct {
	Items []T `json:"items"`
}

type cursorResponse[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"nextCursor" doc:"次ページのcursor。空文字なら最後のページ。"`
}

// countedCursorResponse also tells how many items the list has in all.
type countedCursorResponse[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"nextCursor" doc:"次ページのcursor。空文字なら最後のページ。"`
	Total      int    `json:"total" doc:"条件に合う問題の総数。"`
}

type offsetResponse[T any] struct {
	Items   []T  `json:"items"`
	HasMore bool `json:"hasMore" doc:"trueならoffsetを取得件数分増やして次ページを取得。"`
}

type healthResponse struct {
	Status string `json:"status" example:"ok"`
}

type runtimesResponse struct {
	Replacements  map[string]string      `json:"replacements" doc:"新規提出とコードテストで読み替える旧IDと移行先のID。"`
	Compatibility []submissions.Runtime  `json:"compatibility,omitempty" doc:"保存済みの判定・生成コードと再ジャッジで引き続き使える旧版。"`
	Items         []submissions.Runtime  `json:"items"`
	Maintenance   bool                   `json:"maintenance"`
	Languages     []submissions.Language `json:"languages" doc:"カタログの全言語。今は選べない処理系も含み、メンテナンス中も返す。"`
}

type publicProfileResponse struct {
	StatsPublic bool              `json:"statsPublic"`
	Handle      string            `json:"handle"`
	Avatar      string            `json:"avatar"`
	CreatedAt   time.Time         `json:"createdAt"`
	Accounts    profiles.Accounts `json:"accounts"`
}

type publicIconsResponse struct {
	Items []profiles.Icon `json:"items"`
}

type errorResponse struct {
	Error string `json:"error"`
}

// submitRequest documents the fields of submissions.CreateInput that a submission through the API sets. The sample
// check and the generation jobs of the problem editor stay out.
type submitRequest struct {
	ProblemID string `json:"problemId" format:"uuid" doc:"問題のID。"`
	Runtime   string `json:"runtime" doc:"言語のID。GET /runtimesのitemsにあるidを指定します。" example:"python314"`
	Source    string `json:"source" doc:"ソースコード。128 KiBまでです。"`
	ContestID string `json:"contestId,omitempty" format:"uuid" doc:"コンテストのID。開催中のコンテストの問題に提出するときだけ付けます。"`
}

// The body and the answers of a rejudge, used by both the handler and the schema generator.
type rejudgeRequest struct {
	SubmissionIDs []string `json:"submissionIds,omitempty" maxItems:"100" doc:"リジャッジする提出のID。省略するか空にすると、その問題へのすべての提出が対象です。"`
}

type rejudgeQueued struct {
	Queued int64 `json:"queued" doc:"採点待ちに戻した提出の件数。"`
}

type rejudgePending struct {
	Pending int64 `json:"pending" doc:"リジャッジした提出のうち、採点が終わっていない件数。"`
}

// Route metadata supplies semantics; Huma derives response schemas from Go types.
type publicOperation struct {
	Summary     string
	Description string
	Response    any
	Parameters  []*huma.Param
	Image       bool
}

// accountOperation documents a route that needs an access token. Only the routes the API guide explains are documented
// this way; the rest of an account's routes stay out of the document.
type accountOperation struct {
	publicOperation
	Request  any               // the JSON body, when the route takes one
	Accepted bool              // answers 202 instead of 200
	Errors   map[string]string // statuses beyond 401 and 403, or other words for 400, 404 and 503; empty words drop a status
}

// mineParameter declares mine=1 of a problem's submission list.
func mineParameter() *huma.Param {
	return &huma.Param{Name: "mine", In: "query", Description: "1を指定すると、自分の提出だけを返します。", Schema: &huma.Schema{Type: "string", Enum: []any{"1"}}}
}

func catalogueParameters() []*huma.Param {
	return []*huma.Param{
		{Name: "cursor", In: "query", Description: "前の応答のnextCursor。省略すると先頭から最大50件。", Schema: &huma.Schema{Type: "string", MaxLength: intPointer(512)}},
		{Name: "author", In: "query", Description: "作者のユーザーIDで絞り込み。", Schema: &huma.Schema{Type: "string", Pattern: userHandle.String()}},
		{Name: "tag", In: "query", Description: "タグで絞り込み。表記は完全一致です。GET /tagsのnameを指定してください。", Schema: &huma.Schema{Type: "string", MaxLength: intPointer(tags.MaxLength)}},
	}
}

func iconParameters() []*huma.Param {
	return []*huma.Param{
		{Name: "handles", In: "query", Required: true, Description: "ユーザーIDをカンマで区切って指定します。1件以上、最大20件。", Schema: &huma.Schema{Type: "string"}, Example: "alice,bob"},
	}
}

// problemParameters are the parameters of the public problem list.
func problemParameters() []*huma.Param {
	return append(catalogueParameters(),
		&huma.Param{Name: "contest", In: "query", Description: "コンテストで出題された問題の扱い。onlyはその問題だけ、excludeはそれ以外だけを返します。省略するとすべて返します。", Schema: &huma.Schema{Type: "string", Enum: []any{"only", "exclude"}}},
		&huma.Param{Name: "sort", In: "query", Description: "並び順。省略するとnewest（公開日時の新しい順）。同じ値の問題は、公開日時の新しい順に並べます。難易度で並べるとき、難易度が未設定の問題はどちら向きでも最後です。newest以外はcursorと同時には指定できません（offsetで読み進めます）。", Schema: &huma.Schema{Type: "string", Enum: []any{"newest", "oldest", "solvers-desc", "solvers-asc", "favorites-desc", "difficulty-desc", "difficulty-asc"}, Default: "newest"}, Example: "solvers-desc"},
		&huma.Param{Name: "difficulty", In: "query", Description: "作成者が設定した難易度の範囲。下限-上限の形で、どちらも1〜10、下限は上限以下。指定すると難易度が未設定の問題は外れます。省略するとすべて返します。", Schema: &huma.Schema{Type: "string", Pattern: `^[0-9]{1,2}-[0-9]{1,2}$`}, Example: "3-6"},
		&huma.Param{Name: "offset", In: "query", Description: "先頭からスキップする件数。cursorと同時には指定できません。", Schema: &huma.Schema{Type: "integer", Minimum: floatPointer(0), Maximum: floatPointer(1000000), Default: 0}},
		limitParameter())
}

func offsetParameters() []*huma.Param {
	return []*huma.Param{offsetParameter("先頭からスキップする件数。1ページ最大50件。")}
}

func offsetParameter(description string) *huma.Param {
	return &huma.Param{Name: "offset", In: "query", Description: description, Schema: &huma.Schema{Type: "integer", Minimum: floatPointer(0), Maximum: floatPointer(1000000), Default: 0}}
}

// onsiteParameter declares scope=onsite, which keeps the onsite division of a contest (ADR 0024).
func onsiteParameter(description string) *huma.Param {
	return &huma.Param{Name: "scope", In: "query", Description: description, Schema: &huma.Schema{Type: "string", Enum: []any{"onsite"}}}
}

// onsiteSubmissionParameters are the parameters of a contest's submission lists.
func onsiteSubmissionParameters(offset *huma.Param) []*huma.Param {
	return append([]*huma.Param{offset}, onsiteParameter("onsiteを指定すると、表示した時点でオンサイト区分の参加者（チーム戦では、オンサイトのチームのメンバーと、個人で参加したオンサイトの参加者）がこのコンテストに出した提出だけを返します。スタッフの提出と、参加登録していない人の練習の提出は含みません。"))
}

// listConditionParameters declares the sort order and the filters of a problem's submission list.
func listConditionParameters() []*huma.Param {
	return []*huma.Param{
		{Name: "sort", In: "query", Description: "並び順。newestは提出日時が新しい順（既定）、oldestは古い順、shortestはコード長（バイト数）が短い順、fastestは実行時間（ケースごとのCPU時間の最大）が短い順、scoreは得点が高い順です。実行時間順と得点順では、その値のない提出は最後です。同じ値は提出日時が新しい順に並びます。", Schema: &huma.Schema{Type: "string", Enum: []any{"newest", "oldest", "shortest", "fastest", "score"}, Default: "newest"}},
		{Name: "verdict", In: "query", Description: "採点が終わった提出のうち、この結果のものだけを返します。採点中の提出は含みません。", Schema: &huma.Schema{Type: "string", Enum: []any{"AC", "WA", "TLE", "MLE", "OLE", "RE", "CE", "JE"}}},
		{Name: "language", In: "query", Description: "言語のキー（cpp、pythonなど）。その言語のどの処理系の提出も、今は選べない処理系も含めて返します。runtimeとは同時に指定できません。", Schema: &huma.Schema{Type: "string"}},
		{Name: "runtime", In: "query", Description: "処理系のID（cpp23-gccなど。-isolateや-localは付けません）。languageとは同時に指定できません。", Schema: &huma.Schema{Type: "string"}},
		{Name: "user", In: "query", Description: "提出した人のユーザーID。存在しないユーザーIDなら0件です。空にすると指定なしと同じです。", Schema: &huma.Schema{Type: "string", Pattern: userHandle.String()}},
	}
}

// limitParameter declares the page size of a list.
func limitParameter() *huma.Param {
	return &huma.Param{Name: "limit", In: "query", Description: "1ページの件数。1〜100。省略すると50件。", Schema: &huma.Schema{Type: "integer", Minimum: floatPointer(1), Maximum: floatPointer(100), Default: 50}}
}

// problemFilterParameter narrows a contest's submission list to one problem.
func problemFilterParameter() *huma.Param {
	return &huma.Param{Name: "problem", In: "query", Description: "問題IDを指定すると、その問題への提出だけを返します。", Schema: &huma.Schema{Type: "string", Format: "uuid"}}
}

func intPointer(v int) *int           { return &v }
func floatPointer(v float64) *float64 { return &v }

func newPublicDocumentation() *huma.OpenAPI {
	return &huma.OpenAPI{
		OpenAPI: "3.1.0",
		Info:    &huma.Info{Title: "ShareOJ Public API", Version: "1.0.0", Description: "認証不要の公開・参照APIと、アクセストークンを付けて使うAPIの一部（提出、自分の提出の取得、リジャッジ）です。問題、サンプルケース、コンテスト、公開提出、記事、プロフィールを取得できます。\n\nURLには /api プレフィックスを付けません。公開されていないデータは取得できません。エラー本文は `{\"error\":\"コード\"}` 形式です。アクセストークンの取得方法は[公開APIのガイド](https://www.share-oj.net/docs/api#login)にあります。仕様はルート登録とGoのレスポンス型から起動時に自動生成します。"},
		Servers: []*huma.Server{{URL: "/", Description: "このドキュメントを配信しているAPI"}},
		Components: &huma.Components{Schemas: huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer), SecuritySchemes: map[string]*huma.SecurityScheme{
			"bearer": {Type: "http", Scheme: "bearer", Description: "POST /auth/login で取得したアクセストークン。60分で期限が切れます。"},
		}},
	}
}

func documentPublicRoute(spec *huma.OpenAPI, pattern string, doc publicOperation) {
	spec.AddOperation(documentedOperation(spec, pattern, doc))
}

// documentAccountRoute adds a route that needs an access token: the token, the body, and the errors of an account.
func documentAccountRoute(spec *huma.OpenAPI, pattern string, doc accountOperation) {
	op := documentedOperation(spec, pattern, doc.publicOperation)
	op.Security = []map[string][]string{{"bearer": {}}}
	for status, description := range map[string]string{"401": "アクセストークンがない、または無効", "403": "プロフィールが未登録"} {
		op.Responses[status] = errorAnswer(spec, description)
	}
	for status, description := range doc.Errors {
		if description == "" {
			delete(op.Responses, status)
			continue
		}
		op.Responses[status] = errorAnswer(spec, description)
	}
	if doc.Accepted {
		op.Responses["202"] = op.Responses["200"]
		op.Responses["202"].Description = "受け付けた"
		delete(op.Responses, "200")
	}
	if doc.Request != nil {
		op.RequestBody = &huma.RequestBody{Required: true, Content: map[string]*huma.MediaType{
			"application/json": {Schema: spec.Components.Schemas.Schema(reflect.TypeOf(doc.Request), true, "")},
		}}
	}
	spec.AddOperation(op)
}

func errorAnswer(spec *huma.OpenAPI, description string) *huma.Response {
	return &huma.Response{Description: description, Content: map[string]*huma.MediaType{
		"application/json": {Schema: spec.Components.Schemas.Schema(reflect.TypeFor[errorResponse](), true, "")},
	}}
}

func documentedOperation(spec *huma.OpenAPI, pattern string, doc publicOperation) *huma.Operation {
	method, path, _ := strings.Cut(pattern, " ")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	op := &huma.Operation{
		Method: method, Path: path, OperationID: strings.ToLower(method) + "-" + strings.NewReplacer("/", "-", "{", "", "}", "").Replace(strings.Trim(path, "/")),
		Summary: doc.Summary, Description: doc.Description, Tags: []string{parts[0]}, Parameters: doc.Parameters,
		Responses: map[string]*huma.Response{},
	}
	for _, part := range parts {
		if !strings.HasPrefix(part, "{") {
			continue
		}
		name := strings.Trim(part, "{}")
		schema := &huma.Schema{Type: "string", Format: "uuid", Pattern: problemID.String()}
		if name == "handle" {
			schema = &huma.Schema{Type: "string", Pattern: userHandle.String()}
		}
		op.Parameters = append(op.Parameters, &huma.Param{Name: name, In: "path", Required: true, Schema: schema})
	}
	if doc.Image {
		op.Responses["200"] = &huma.Response{Description: "公開コンテンツで参照される画像", Content: map[string]*huma.MediaType{
			"image/png":  {Schema: &huma.Schema{Type: "string", Format: "binary"}},
			"image/jpeg": {Schema: &huma.Schema{Type: "string", Format: "binary"}},
		}}
	} else {
		op.Responses["200"] = &huma.Response{Description: "成功", Content: map[string]*huma.MediaType{
			"application/json": {Schema: spec.Components.Schemas.Schema(reflect.TypeOf(doc.Response), true, "")},
		}}
	}
	if path != "/health" {
		for status, description := range map[string]string{"400": "パラメータが不正", "404": "存在しない、または公開されていない", "503": "データベースまたはストレージを利用できない"} {
			op.Responses[status] = errorAnswer(spec, description)
		}
	}
	return op
}

//go:embed swagger.html
var swaggerHTML []byte

func registerDocumentation(mux routeMux, spec *huma.OpenAPI) {
	// Serialize once after registration. Requests never mutate the schema registry.
	data, err := json.Marshal(spec)
	if err != nil {
		panic(err)
	}
	mux.HandleFunc("GET /openapi.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(data)
	})
	ui := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(swaggerHTML)
	}
	mux.HandleFunc("GET /docs", ui)
	mux.HandleFunc("GET /docs/{$}", ui)
}
