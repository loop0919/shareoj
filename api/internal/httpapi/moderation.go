package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"judge/api/internal/moderation"
)

// moderationHandler is the operator's terminal side of suspending accounts, which scripts/moderation.mjs calls. Every
// route answers as if it did not exist to anyone but an operator.
type moderationHandler struct {
	Moderation *moderation.Store
	Operators  map[string]bool
}

// allowed reports whether the caller is an operator; if not it has answered.
func (h moderationHandler) allowed(w http.ResponseWriter, owner string) bool {
	if !h.Operators[owner] {
		authError(w, http.StatusNotFound, "not_found")
		return false
	}
	return true
}

// resolve finds the account a target names, answering when there is none.
func (h moderationHandler) resolve(w http.ResponseWriter, r *http.Request, target string) (moderation.Target, bool) {
	if target == "" {
		authError(w, http.StatusNotFound, "target_not_found")
		return moderation.Target{}, false
	}
	t, err := h.Moderation.Resolve(r.Context(), target)
	if errors.Is(err, moderation.ErrNotFound) {
		authError(w, http.StatusNotFound, "target_not_found")
		return t, false
	}
	if err != nil {
		authError(w, http.StatusServiceUnavailable, "database_unavailable")
		return t, false
	}
	return t, true
}

func (h moderationHandler) target(w http.ResponseWriter, r *http.Request, owner string) {
	if !h.allowed(w, owner) {
		return
	}
	if t, ok := h.resolve(w, r, r.URL.Query().Get("target")); ok {
		writeAuthJSON(w, http.StatusOK, map[string]moderation.Target{"target": t})
	}
}

func (h moderationHandler) list(w http.ResponseWriter, r *http.Request, owner string) {
	if !h.allowed(w, owner) {
		return
	}
	active, err := h.Moderation.Active(r.Context())
	if err != nil {
		authError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	if active == nil {
		active = []moderation.Outcome{}
	}
	writeAuthJSON(w, http.StatusOK, map[string][]moderation.Outcome{"suspensions": active})
}

func (h moderationHandler) suspend(w http.ResponseWriter, r *http.Request, owner string) {
	if !h.allowed(w, owner) {
		return
	}
	var in struct {
		Target string `json:"target"`
	}
	if !readAuthJSON(w, r, &in) {
		return
	}
	t, ok := h.resolve(w, r, in.Target)
	if !ok {
		return
	}
	if t.Operator {
		authError(w, http.StatusConflict, "target_is_operator")
		return
	}
	out, err := h.Moderation.Suspend(r.Context(), t.Owner)
	switch {
	case errors.Is(err, moderation.ErrNotFound):
		authError(w, http.StatusNotFound, "target_not_found")
	case errors.Is(err, moderation.ErrOperator):
		authError(w, http.StatusConflict, "target_is_operator")
	case err != nil:
		authError(w, http.StatusServiceUnavailable, "database_unavailable")
	default:
		writeAuthJSON(w, http.StatusOK, map[string]moderation.Outcome{"suspension": out})
	}
}

func (h moderationHandler) lift(w http.ResponseWriter, r *http.Request, owner string) {
	if !h.allowed(w, owner) {
		return
	}
	number, err := strconv.ParseInt(r.PathValue("number"), 10, 64)
	if err != nil || number <= 0 {
		authError(w, http.StatusNotFound, "suspension_not_found")
		return
	}
	out, err := h.Moderation.Lift(r.Context(), number)
	switch {
	case errors.Is(err, moderation.ErrNotFound):
		authError(w, http.StatusNotFound, "suspension_not_found")
	case errors.Is(err, moderation.ErrHandleTaken):
		authError(w, http.StatusConflict, "handle_taken")
	case err != nil:
		authError(w, http.StatusServiceUnavailable, "database_unavailable")
	default:
		writeAuthJSON(w, http.StatusOK, map[string]moderation.Outcome{"suspension": out})
	}
}
