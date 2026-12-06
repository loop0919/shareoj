package httpapi

import (
	"context"
	"net/http"
	"sync"
	"time"

	"judge/api/internal/problems"
	"judge/api/internal/submissions"
)

type statsResponse struct {
	Problems    int `json:"problems" doc:"公開中の問題の数。GET /problemsのtotalと同じ。"`
	Submissions int `json:"submissions" doc:"提出の数。下書きへの提出と開催中のコンテストへの提出も数えます。サンプルの実行、テストケースの生成と検証、コード実行は数えません。"`
}

// statsCacheTTL bounds how stale the counts get. Counting the submissions reads the whole table, so each API instance
// counts at most once in this period.
const statsCacheTTL = 5 * time.Minute

type statsHandler struct {
	Problems    *problems.Store
	Submissions *submissions.Store
	cache       *statsCache
}

func (p statsHandler) stats(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if p.Problems == nil || p.Submissions == nil {
		authError(w, 503, "database_unavailable")
		return
	}
	value, err := p.cache.get(r.Context(), p.count)
	if err != nil {
		authError(w, 503, "database_unavailable")
		return
	}
	writeAuthJSON(w, 200, value)
}

func (p statsHandler) count(ctx context.Context) (statsResponse, error) {
	problemCount, err := p.Problems.PublicCount(ctx, problems.ListFilter{})
	if err != nil {
		return statsResponse{}, err
	}
	submissionCount, err := p.Submissions.Count(ctx)
	return statsResponse{Problems: problemCount, Submissions: submissionCount}, err
}

// statsCache keeps the last counts for ttl. A failed count is not kept, so the next read counts again.
type statsCache struct {
	ttl time.Duration
	now func() time.Time

	mu    sync.Mutex
	at    time.Time
	value statsResponse
	held  bool
}

func (c *statsCache) get(ctx context.Context, load func(context.Context) (statsResponse, error)) (statsResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.held && now.Sub(c.at) < c.ttl {
		return c.value, nil
	}
	value, err := load(ctx)
	if err != nil {
		return statsResponse{}, err
	}
	c.at, c.value, c.held = now, value, true
	return value, nil
}
