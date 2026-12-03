package httpapi

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"judge/api/internal/capacity"
	"judge/api/internal/moderation"
)

// discordHandler answers the interactions Discord sends for the operator's /ban, /unban and /capacity commands,
// which scripts/discord-commands.mjs registers, and for the buttons of the /ban confirmation.
type discordHandler struct {
	Moderation *moderation.Store
	// Capacity is the store of /capacity; without it the command is unknown.
	Capacity *capacity.Store
	Key      ed25519.PublicKey
	// Guild and User are the operator's server and Discord account, the only ones whose interactions run. So a
	// confirmation's buttons work only for the operator, who asked for it.
	Guild, User string
}

// Interaction types, and the types of the responses to them.
const (
	discordPing      = 1
	discordCommand   = 2
	discordComponent = 3
	// discordNew posts a new message; discordUpdate replaces the message whose button was pressed.
	discordNew    = 4
	discordUpdate = 7
	// discordEphemeral shows a message to its recipient alone.
	discordEphemeral = 64
	// discordBodyLimit is far above what Discord sends for these commands and their buttons.
	discordBodyLimit = 16 << 10
)

var japanTime = time.FixedZone("JST", 9*60*60)

type discordInteraction struct {
	Type    int    `json:"type"`
	GuildID string `json:"guild_id"`
	// Member is absent from a direct message, which names its sender in another field, so one never runs.
	Member *struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	} `json:"member"`
	Data struct {
		Name     string          `json:"name"`
		CustomID string          `json:"custom_id"`
		Options  []discordOption `json:"options"`
	} `json:"data"`
}

// discordOption is an option of a command, or a subcommand (type 1) with the options of its own.
type discordOption struct {
	Name    string          `json:"name"`
	Type    int             `json:"type"`
	Value   json.RawMessage `json:"value"`
	Options []discordOption `json:"options"`
}

type discordResponse struct {
	Type int             `json:"type"`
	Data *discordMessage `json:"data,omitempty"`
}

type discordMessage struct {
	Content string `json:"content"`
	Flags   int    `json:"flags,omitempty"`
	// Components is empty, not left out, in an update, which so removes the buttons.
	Components      []discordRow    `json:"components,omitzero"`
	AllowedMentions discordMentions `json:"allowed_mentions"`
}

type (
	discordRow struct {
		Type       int             `json:"type"`
		Components []discordButton `json:"components"`
	}
	discordButton struct {
		Type     int    `json:"type"`
		Style    int    `json:"style"`
		Label    string `json:"label"`
		CustomID string `json:"custom_id"`
	}
	discordMentions struct {
		Parse []string `json:"parse"`
	}
)

func (h discordHandler) interactions(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, discordBodyLimit))
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	// Discord signs the timestamp followed by the body, which is parsed only once the signature holds.
	signature, decodeErr := hex.DecodeString(r.Header.Get("X-Signature-Ed25519"))
	if err != nil || decodeErr != nil || !ed25519.Verify(h.Key, append([]byte(r.Header.Get("X-Signature-Timestamp")), body...), signature) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var in discordInteraction
	if json.Unmarshal(body, &in) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// Discord pings the address when it is registered, from no server and no account.
	if in.Type == discordPing {
		writeAuthJSON(w, http.StatusOK, discordResponse{Type: discordPing})
		return
	}
	if in.GuildID != h.Guild || in.Member == nil || in.Member.User.ID != h.User {
		writeAuthJSON(w, http.StatusOK, discordNotice("権限がありません。"))
		return
	}
	writeAuthJSON(w, http.StatusOK, h.dispatch(ctx, in))
}

// dispatch runs the operator's interaction. One that the registered commands and buttons cannot send, such as a
// command without its required option, runs nothing.
func (h discordHandler) dispatch(ctx context.Context, in discordInteraction) discordResponse {
	switch in.Type {
	case discordCommand:
		switch in.Data.Name {
		case "ban":
			var target string
			if in.option("target", &target) {
				return h.ban(ctx, target)
			}
		case "unban":
			var number int64
			if in.option("number", &number) && number > 0 {
				return h.unban(ctx, number)
			}
		case "capacity":
			if h.Capacity != nil && len(in.Data.Options) > 0 && in.Data.Options[0].Type == 1 {
				if answer, ok := h.capacityCommand(ctx, in.Data.Options[0]); ok {
					return answer
				}
			}
		}
	case discordComponent:
		if in.Data.CustomID == "cancel" {
			return discordReply(discordUpdate, "やめました。")
		}
		if owner, ok := strings.CutPrefix(in.Data.CustomID, "suspend:"); ok && owner != "" {
			return h.suspend(ctx, owner)
		}
	}
	return discordNotice("知らない操作です。")
}

// option decodes the command's option of the name into value, and reports whether it is there with value's type.
func (in discordInteraction) option(name string, value any) bool {
	return readOption(in.Data.Options, name, value)
}

// readOption decodes the option of the name among options, like discordInteraction.option does.
func readOption(options []discordOption, name string, value any) bool {
	for _, o := range options {
		if o.Name == name {
			return json.Unmarshal(o.Value, value) == nil
		}
	}
	return false
}

// ban asks the operator to confirm the suspension of the target's owner, or sweeps an account suspended already.
func (h discordHandler) ban(ctx context.Context, target string) discordResponse {
	t, err := h.Moderation.Resolve(ctx, target)
	switch {
	case errors.Is(err, moderation.ErrNotFound):
		return discordReply(discordNew, "対象が見つかりません。")
	case err != nil:
		return discordReply(discordNew, discordFailure)
	case t.Operator:
		return discordReply(discordNew, "運営者は停止できません。")
	case t.Suspension != 0:
		// Suspending again takes down what the account published since, which needs no confirmation.
		return discordReply(discordNew, h.suspension(ctx, t.Owner))
	}
	answer := discordReply(discordNew, fmt.Sprintf("%s を停止しますか？\n登録: %s\n公開中: 問題 %d、記事 %d、コンテスト %d\n提出: %d",
		discordName(t.Handle), t.CreatedAt.In(japanTime).Format("2006-01-02 15:04 JST"), t.Problems, t.Posts, t.Contests, t.Submissions))
	answer.Data.Components = []discordRow{{Type: 1, Components: []discordButton{
		{Type: 2, Style: 4, Label: "停止する", CustomID: "suspend:" + t.Owner},
		{Type: 2, Style: 2, Label: "やめる", CustomID: "cancel"},
	}}}
	return answer
}

// suspend suspends the owner, as the confirmation's button asks, and replaces the confirmation with the outcome.
func (h discordHandler) suspend(ctx context.Context, owner string) discordResponse {
	return discordReply(discordUpdate, h.suspension(ctx, owner))
}

// suspension suspends the owner, or sweeps an account suspended already, and tells the outcome.
func (h discordHandler) suspension(ctx context.Context, owner string) string {
	out, err := h.Moderation.Suspend(ctx, owner)
	switch {
	case errors.Is(err, moderation.ErrNotFound):
		return "対象が見つかりません。"
	case errors.Is(err, moderation.ErrOperator):
		return "運営者は停止できません。"
	case err != nil:
		return discordFailure
	case out.Already:
		return discordSuspended(out)
	}
	return fmt.Sprintf("#%d %s を停止しました。問題 %d、記事 %d、コンテスト %d を非公開にしました。取り消すには `/unban number:%d`",
		out.Number, discordName(out.Handle), out.Problems, out.Posts, out.Contests, out.Number)
}

// unban lifts the suspension of the number without asking again.
func (h discordHandler) unban(ctx context.Context, number int64) discordResponse {
	out, err := h.Moderation.Lift(ctx, number)
	var content string
	switch {
	case errors.Is(err, moderation.ErrNotFound):
		content = fmt.Sprintf("#%d は見つかりません。", number)
	case errors.Is(err, moderation.ErrHandleTaken):
		content = fmt.Sprintf("#%d を取り消せません。元のユーザーID %s がほかの人に使われています。", number, discordName(out.Handle))
	case err != nil:
		content = discordFailure
	case out.Already:
		content = fmt.Sprintf("#%d はすでに取り消しています。", number)
	default:
		content = fmt.Sprintf("#%d %s の停止を取り消しました。コンテスト %d を戻しました。問題と記事は非公開のままです。", number, discordName(out.Handle), out.Contests)
	}
	return discordReply(discordNew, content)
}

// discordFailure asks for the operation again: a failed suspension or lift changes nothing.
const discordFailure = "失敗しました。もう一度実行してください。"

// discordSuspended tells a suspension run on an account suspended already, with what it took down this time.
func discordSuspended(out moderation.Outcome) string {
	swept := ""
	if out.Problems+out.Posts+out.Contests > 0 {
		swept = fmt.Sprintf("追加で問題 %d、記事 %d、コンテスト %d を非公開にしました。", out.Problems, out.Posts, out.Contests)
	}
	return fmt.Sprintf("%s はすでに停止しています（#%d）。%s取り消すには `/unban number:%d`", discordName(out.Handle), out.Number, swept, out.Number)
}

// discordName is the handle the account chose, or what stands for an account deleted before, which has none. The
// handle is code, so that Discord shows it as it is: a handle may have underscores, which it would read as emphasis.
func discordName(handle string) string {
	if handle == "" {
		return "退会したユーザー"
	}
	return "`" + handle + "`"
}

// discordReply is a message everyone in the channel sees, which mentions nobody.
func discordReply(kind int, content string) discordResponse {
	message := &discordMessage{Content: content, AllowedMentions: discordMentions{Parse: []string{}}}
	if kind == discordUpdate {
		message.Components = []discordRow{}
	}
	return discordResponse{Type: kind, Data: message}
}

// discordNotice is a new message only its recipient sees.
func discordNotice(content string) discordResponse {
	answer := discordReply(discordNew, content)
	answer.Data.Flags = discordEphemeral
	return answer
}
