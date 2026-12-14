package httpapi

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image/png"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"judge/api/internal/database"
	"judge/api/internal/profiles"
)

var userHandle = regexp.MustCompile(`^[a-z][a-z0-9_]{2,19}$`)

// Accept only bounded PNGs and re-encode them to discard metadata and trailing data.
func cleanAvatar(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if len(value) > 180000 || !strings.HasPrefix(value, "data:image/png;base64,") {
		return "", errors.New("invalid avatar")
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, "data:image/png;base64,"))
	if err != nil {
		return "", err
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 256 || cfg.Height > 256 {
		return "", errors.New("invalid dimensions")
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err = png.Encode(&buf, img); err != nil {
		return "", err
	}
	result := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	if len(result) > 180000 {
		return "", errors.New("avatar too large")
	}
	return result, nil
}

func (p profileHandler) profile(w http.ResponseWriter, r *http.Request, owner string) {
	if p.Profiles == nil {
		authError(w, 503, "database_unavailable")
		return
	}
	if r.Method == http.MethodGet {
		profile, err := p.Profiles.Get(r.Context(), owner)
		if errors.Is(err, profiles.ErrNotFound) {
			writeAuthJSON(w, 200, map[string]any{"profile": nil})
			return
		}
		if err != nil {
			authError(w, 503, "database_unavailable")
			return
		}
		writeAuthJSON(w, 200, map[string]any{"profile": profile})
		return
	}
	var input struct {
		Accounts profiles.Accounts `json:"accounts"`
		Handle   string            `json:"handle"`
		Avatar   string            `json:"avatar"`
		Version  int64             `json:"version"`
	}
	if !readJSONBody(w, r, &input, 200<<10) {
		return
	}
	input.Handle = strings.ToLower(strings.TrimSpace(input.Handle))
	if !userHandle.MatchString(input.Handle) || profiles.DeletedHandle.MatchString(input.Handle) || input.Version < 0 || input.Version > 9007199254740990 {
		authError(w, 400, "invalid_profile")
		return
	}
	if !cleanAccounts(&input.Accounts) {
		authError(w, 400, "invalid_accounts")
		return
	}
	avatar, err := cleanAvatar(input.Avatar)
	if err != nil {
		authError(w, 400, "invalid_avatar")
		return
	}
	result, err := p.Profiles.Save(r.Context(), owner, input.Handle, avatar, input.Version, input.Accounts)
	var limited *database.HandleChangeError
	switch {
	case errors.As(err, &limited):
		w.Header().Set("Retry-After", strconv.Itoa(limited.RetryAfter))
		authError(w, http.StatusTooManyRequests, "handle_change_limit")
	case errors.Is(err, profiles.ErrHandleTaken):
		authError(w, 409, "handle_taken")
	case errors.Is(err, profiles.ErrConflict):
		authError(w, 409, "profile_conflict")
	case err != nil:
		authError(w, 503, "database_unavailable")
	default:
		writeAuthJSON(w, 200, map[string]any{"profile": result})
	}
}

// folderView saves the folder view beta apart from the profile. Saving the profile checks its version, so a switch
// that bumped it would make a settings page left open fail to save.
func (p profileHandler) folderView(w http.ResponseWriter, r *http.Request, owner string) {
	if p.Profiles == nil {
		authError(w, 503, "database_unavailable")
		return
	}
	var input struct {
		Enabled *bool `json:"enabled"`
	}
	if !readAuthJSON(w, r, &input) {
		return
	}
	if input.Enabled == nil {
		authError(w, 400, "invalid_request")
		return
	}
	err := p.Profiles.SetFolderView(r.Context(), owner, *input.Enabled)
	switch {
	case errors.Is(err, profiles.ErrDeleted):
		authError(w, 401, "account_deleted")
	case errors.Is(err, profiles.ErrNotFound):
		authError(w, 403, "profile_required")
	case err != nil:
		authError(w, 503, "database_unavailable")
	default:
		writeAuthJSON(w, 200, map[string]bool{"enabled": *input.Enabled})
	}
}

func (p profileHandler) publicProfile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	handle := r.PathValue("handle")
	if !userHandle.MatchString(handle) {
		authError(w, 404, "not_found")
		return
	}
	if p.Profiles == nil {
		authError(w, 503, "database_unavailable")
		return
	}
	profile, err := p.Profiles.GetByHandle(r.Context(), handle)
	if errors.Is(err, profiles.ErrNotFound) {
		authError(w, 404, "not_found")
		return
	}
	if err != nil {
		authError(w, 503, "database_unavailable")
		return
	}
	writeAuthJSON(w, 200, publicProfileResponse{StatsPublic: profile.StatsPublic, Handle: profile.Handle, Avatar: profile.Avatar, CreatedAt: profile.CreatedAt, Accounts: profile.Accounts})
}

// An icon is at most 180,000 bytes (cleanAvatar), so this many of them stay well under the 6 MB a Lambda may answer.
const maxIconHandles = 20

// publicIcons answers the icons of a page of names at once, so a list of people costs one request, not one each.
func (p profileHandler) publicIcons(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	handles := strings.Split(r.URL.Query().Get("handles"), ",")
	if len(handles) > maxIconHandles {
		authError(w, 400, "invalid_request")
		return
	}
	for _, handle := range handles {
		if !userHandle.MatchString(handle) {
			authError(w, 400, "invalid_request")
			return
		}
	}
	if p.Profiles == nil {
		authError(w, 503, "database_unavailable")
		return
	}
	items, err := p.Profiles.Icons(r.Context(), handles)
	if err != nil {
		authError(w, 503, "database_unavailable")
		return
	}
	writeAuthJSON(w, 200, publicIconsResponse{Items: items})
}

var accountPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^[A-Za-z0-9_]{1,15}$`),
	regexp.MustCompile(`^[A-Za-z0-9_]{1,16}$`),
	regexp.MustCompile(`^[A-Za-z0-9_.-]{3,24}$`),
	regexp.MustCompile(`^[0-9]{1,20}$`),
}

func cleanAccounts(accounts *profiles.Accounts) bool {
	for i, value := range []*string{&accounts.X, &accounts.AtCoder, &accounts.Codeforces, &accounts.Yukicoder} {
		*value = strings.TrimSpace(*value)
		if i == 0 {
			*value = strings.TrimPrefix(*value, "@")
		}
		if *value != "" && !accountPatterns[i].MatchString(*value) {
			return false
		}
	}
	return true
}
