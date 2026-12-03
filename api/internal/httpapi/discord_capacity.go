package httpapi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"judge/api/internal/capacity"
	"judge/api/internal/moderation"
)

// discordLimit is how many characters a Discord message holds, counted as the characters Discord counts.
const discordLimit = 2000

// capacityCommand runs the subcommand of /capacity. It reports false for one the registered command cannot send, such
// as a subcommand without its required option, which runs nothing.
func (h discordHandler) capacityCommand(ctx context.Context, sub discordOption) (discordResponse, bool) {
	switch sub.Name {
	case "set":
		var contest string
		var most, least int64
		if !readOption(sub.Options, "contest", &contest) || !readOption(sub.Options, "max", &most) {
			return discordResponse{}, false
		}
		// The minimum is optional, and absent means a constant plan.
		readOption(sub.Options, "min", &least)
		return discordReply(discordNew, h.capacitySet(ctx, contest, capacity.Plan{Max: int(most), Min: int(least)})), true
	case "clear":
		var contest string
		if !readOption(sub.Options, "contest", &contest) {
			return discordResponse{}, false
		}
		return discordReply(discordNew, h.capacityClear(ctx, contest)), true
	case "list":
		return discordReply(discordNew, h.capacityList(ctx)), true
	}
	return discordResponse{}, false
}

// discordWhen is the time as the operator reads it: JST, with no zero before the month, day and hour.
func discordWhen(t time.Time) string {
	t = t.In(japanTime)
	return fmt.Sprintf("%d/%d %d:%02d", int(t.Month()), t.Day(), t.Hour(), t.Minute())
}

func discordPeriod(c capacity.Contest) string {
	return discordWhen(c.StartsAt) + "〜" + discordWhen(c.EndsAt)
}

func (h discordHandler) capacitySet(ctx context.Context, raw string, plan capacity.Plan) string {
	id, ok := capacity.ParseContest(raw)
	if !ok {
		return "コンテストのURLかIDを指定してください。"
	}
	c, previous, status, err := h.Capacity.Set(ctx, id, plan)
	var many capacity.TooManyError
	switch {
	case errors.Is(err, capacity.ErrNotFound):
		return "コンテストが見つかりません。"
	case errors.Is(err, capacity.ErrHidden):
		return "隠したコンテストには設定できません。"
	case errors.Is(err, capacity.ErrEnded):
		return "終わったコンテストには設定できません。"
	case errors.Is(err, capacity.ErrInvalid):
		return "min は max 以下にしてください。"
	case errors.As(err, &many):
		return fmt.Sprintf("いまの台は%d台までです。", many.Pool)
	case err != nil || c.Plan == nil:
		return discordFailure
	}
	before := "設定なし"
	if previous != nil {
		before = "「" + previous.String() + "」"
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%s（%s）を「%s」にしました（前は%s）。", moderation.QuoteTitle(c.Title), discordPeriod(c), c.Plan, before)
	window := capacity.PlanWindow(c.StartsAt, c.EndsAt)
	switch {
	case window.Open(time.Now()):
		out.WriteString("1分以内に反映します。")
	case c.Plan.Max == 1:
		out.WriteString("台は増やしません。")
	default:
		fmt.Fprintf(&out, "%s から台を増やします。", discordWhen(window.Opens))
	}
	if !status.Known {
		out.WriteString("台の数が分からないため、上限は確かめていません。")
	}
	return out.String()
}

func (h discordHandler) capacityClear(ctx context.Context, raw string) string {
	id, ok := capacity.ParseContest(raw)
	if !ok {
		return "コンテストのURLかIDを指定してください。"
	}
	// The settings that the automatic rule reads are fetched first, so that a failure here changes nothing.
	status, err := h.Capacity.Status(ctx)
	if err != nil {
		return discordFailure
	}
	c, previous, err := h.Capacity.Clear(ctx, id)
	switch {
	case errors.Is(err, capacity.ErrNotFound):
		return "コンテストが見つかりません。"
	case err != nil:
		return discordFailure
	case previous == nil:
		return fmt.Sprintf("%s には設定がありません。", moderation.QuoteTitle(c.Title))
	}
	reply := fmt.Sprintf("%s の設定を消しました（前は「%s」）。", moderation.QuoteTitle(c.Title), previous)
	switch c.Auto {
	case capacity.AutoOn:
		return reply + fmt.Sprintf("参加登録 %d人なので、自動で最初の3時間を%d台にします。", c.Participants, status.DefaultHosts)
	case capacity.AutoFew:
		return reply + fmt.Sprintf("参加登録が%d人未満なので、台を増やしません。", status.MinParticipants)
	case capacity.AutoOver:
		return reply + "最初の3時間を過ぎているので、自動では台を増やしません。"
	}
	return reply + "8時間の制限に当たるので、台を増やしません。"
}

func (h discordHandler) capacityList(ctx context.Context) string {
	contests, more, status, err := h.Capacity.List(ctx)
	if err != nil {
		return discordFailure
	}
	return capacityListContent(contests, more, status, discordLimit)
}

// capacityListContent is one line for each contest and a last line for the pool, within limit characters. It stops
// adding contests before the limit, and counts the contests it left out, with the rest the store did not return.
func capacityListContent(contests []capacity.Contest, more int, status capacity.PoolStatus, limit int) string {
	last := fmt.Sprintf("いま採点できる台: %d台 / 全%d台（目標 %d台）", status.Judging, status.Pool, status.Target)
	if !status.Known {
		last = "台の数は分かりません。"
	}
	lines := []string{}
	if len(contests) == 0 {
		lines = append(lines, "終わっていないコンテストはありません。")
	}
	// Room for the longest rest line, which is "ほか 99999 件", so that adding it never exceeds the limit.
	const rest = "\nほか 99999 件"
	used := utf8.RuneCountInString(last) + 1 + utf8.RuneCountInString(rest)
	for i, c := range contests {
		line := capacityLine(c, status)
		used += utf8.RuneCountInString(line) + 1
		if used > limit {
			more += len(contests) - i
			break
		}
		lines = append(lines, line)
	}
	if more > 0 {
		lines = append(lines, fmt.Sprintf("ほか %d 件", more))
	}
	return strings.Join(append(lines, last), "\n")
}

func capacityLine(c capacity.Contest, status capacity.PoolStatus) string {
	var setting string
	switch {
	case c.Plan != nil:
		setting = c.Plan.String()
	case c.Auto == capacity.AutoOn:
		setting = fmt.Sprintf("設定なし（自動：%d台、最初の3時間）", status.DefaultHosts)
	case c.Auto == capacity.AutoFew:
		setting = fmt.Sprintf("設定なし（参加登録が%d人未満なので増やさない）", status.MinParticipants)
	case c.Auto == capacity.AutoOver:
		setting = "設定なし（最初の3時間を過ぎたので増やさない）"
	default:
		setting = "設定なし（8時間の制限で増やさない）"
	}
	if c.Target > 0 {
		setting += fmt.Sprintf("（いま%d台）", c.Target)
	}
	return fmt.Sprintf("- %s %s　参加登録 %d人　%s", moderation.QuoteTitle(c.Title), discordPeriod(c), c.Participants, setting)
}
