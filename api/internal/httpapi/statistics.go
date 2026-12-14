package httpapi

import (
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"judge/api/internal/profiles"
)

func (p profileHandler) visibility(w http.ResponseWriter, r *http.Request, owner string) {
	if p.Profiles == nil {
		authError(w, 503, "database_unavailable")
		return
	}
	var change *profiles.Visibility
	if r.Method == http.MethodPut {
		var input struct {
			Public   *bool `json:"public"`
			Activity *bool `json:"activity"`
			Named    *bool `json:"named"`
		}
		if !readAuthJSON(w, r, &input) {
			return
		}
		if input.Public == nil || input.Activity == nil || input.Named == nil {
			authError(w, 400, "invalid_request")
			return
		}
		change = &profiles.Visibility{Public: *input.Public, Activity: *input.Activity, Named: *input.Named}
	}
	value, err := p.Profiles.Visibility(r.Context(), owner, change)
	if err != nil {
		authError(w, 503, "database_unavailable")
		return
	}
	writeAuthJSON(w, 200, value)
}

func (p profileHandler) statistics(w http.ResponseWriter, r *http.Request, owner string) {
	w.Header().Set("Cache-Control", "no-store")
	handle := r.PathValue("handle")
	if owner == "" && !userHandle.MatchString(handle) {
		authError(w, 404, "not_found")
		return
	}
	if p.Profiles == nil {
		authError(w, 503, "database_unavailable")
		return
	}
	result, err := p.Profiles.Statistics(r.Context(), handle, owner)
	switch {
	case errors.Is(err, profiles.ErrNotFound):
		authError(w, 404, "not_found")
	case err != nil:
		authError(w, 503, "database_unavailable")
	default:
		writeAuthJSON(w, 200, result)
	}
}

func rankingParameters() []*huma.Param {
	return []*huma.Param{
		{Name: "metric", In: "query", Required: true, Description: "実績の項目。longest、favorites、solvers、people、roundLongestは全期間のみ。", Schema: &huma.Schema{Type: "string", Enum: []any{"solved", "languages", "acDays", "longest", "published", "tested", "favorites", "solvers", "people", "rounds", "easy", "hard", "both", "roundLongest", "new"}}},
		{Name: "period", In: "query", Description: "日本時間の年（YYYY）または月（YYYY-MM）。省略時は全期間。", Schema: &huma.Schema{Type: "string", Pattern: `^[0-9]{4}(-[0-9]{2})?$`}},
		offsetParameter("先頭からスキップする件数。1ページ最大50件。"),
	}
}

func (p profileHandler) rankings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	offset, ok := pageOffset(w, r)
	if !ok {
		return
	}
	if p.Profiles == nil {
		authError(w, 503, "database_unavailable")
		return
	}
	q := r.URL.Query()
	result, err := p.Profiles.Ranking(r.Context(), q.Get("metric"), q.Get("period"), offset)
	switch {
	case errors.Is(err, profiles.ErrRanking):
		authError(w, 400, "invalid_request")
	case err != nil:
		authError(w, 503, "database_unavailable")
	default:
		writeAuthJSON(w, 200, result)
	}
}
