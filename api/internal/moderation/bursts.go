package moderation

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

// BurstConfig sets how many publications within a window make a burst. A zero count or window turns the check off.
type BurstConfig struct {
	AccountCount  int
	AccountWindow time.Duration
	SiteCount     int
	SiteWindow    time.Duration
}

type Published struct{ Kind, ID, Title string } // Kind: "problem" "post" "contest"

type Count struct {
	Handle string // "" for a deleted account
	Total  int
}

type Burst struct {
	Site         bool
	Owner        string
	Handle       string // "" for a deleted account
	RegisteredAt time.Time
	Window       time.Duration
	Problems     int
	Posts        int
	Contests     int
	Items        []Published // newest first, at most 5; empty for the site
	Top          []Count     // site only, most first, at most 3
}

const (
	maxItems = 5
	maxTop   = 3
	// alertCooldown is how long a reported subject stays quiet.
	alertCooldown = "1 hour"
)

// publication is one public problem, post or contest, with its owner's profile.
type publication struct {
	owner      string
	kind       string
	id         string
	title      string
	age        time.Duration
	handle     string // "" for a deleted or missing profile
	registered time.Time
}

// Bursts returns what exceeds the thresholds and records it as reported. A subject reported within the hour is left out.
// If recording one fails, it returns with the error the bursts it recorded before, which are still to be sent.
func (s *Store) Bursts(ctx context.Context, cfg BurstConfig) ([]Burst, error) {
	account := cfg.AccountCount > 0 && cfg.AccountWindow > 0
	site := cfg.SiteCount > 0 && cfg.SiteWindow > 0
	if !account && !site {
		return nil, nil
	}
	widest := time.Duration(0)
	if account {
		widest = cfg.AccountWindow
	}
	if site && cfg.SiteWindow > widest {
		widest = cfg.SiteWindow
	}
	pubs, err := s.recentPublications(ctx, widest)
	if err != nil {
		return nil, err
	}
	var bursts []Burst
	if account {
		byOwner := map[string][]publication{}
		var owners []string
		for _, p := range pubs {
			if p.age > cfg.AccountWindow {
				continue
			}
			if _, ok := byOwner[p.owner]; !ok {
				owners = append(owners, p.owner)
			}
			byOwner[p.owner] = append(byOwner[p.owner], p)
		}
		for _, owner := range owners {
			list := byOwner[owner]
			if len(list) < cfg.AccountCount {
				continue
			}
			b := Burst{Owner: owner, Handle: list[0].handle, RegisteredAt: list[0].registered, Window: cfg.AccountWindow}
			tally(&b, list)
			for i := 0; i < len(list) && i < maxItems; i++ {
				b.Items = append(b.Items, Published{Kind: list[i].kind, ID: list[i].id, Title: list[i].title})
			}
			bursts = append(bursts, b)
		}
	}
	if site {
		var list []publication
		for _, p := range pubs {
			if p.age <= cfg.SiteWindow {
				list = append(list, p)
			}
		}
		if len(list) >= cfg.SiteCount {
			b := Burst{Site: true, Window: cfg.SiteWindow}
			tally(&b, list)
			b.Top = topOwners(list)
			bursts = append(bursts, b)
		}
	}
	var reported []Burst
	for _, b := range bursts {
		ok, err := s.markAlerted(ctx, b.subject())
		if err != nil {
			return reported, err
		}
		if ok {
			reported = append(reported, b)
		}
	}
	return reported, nil
}

// Unmark forgets that the burst was reported, as when its message could not be sent, so that the next call returns it.
func (s *Store) Unmark(ctx context.Context, b Burst) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM publication_alerts WHERE subject=$1`, b.subject())
	return err
}

// subject names the burst in publication_alerts: its owner, or "site".
func (b Burst) subject() string {
	if b.Site {
		return "site"
	}
	return b.Owner
}

// recentPublications lists what became public within the window, newest first. Problems of a contest are left out,
// since a contest's end publishes them all at once. A suspended account's work is unpublished or hidden already.
func (s *Store) recentPublications(ctx context.Context, window time.Duration) ([]publication, error) {
	rows, err := s.Pool.Query(ctx, `SELECT x.owner, x.kind, x.id, x.title, EXTRACT(EPOCH FROM clock_timestamp()-x.at)::float8, COALESCE(p.handle,''), COALESCE(p.created_at,'epoch'::timestamptz), p.deleted_at IS NOT NULL, p.owner_id IS NULL
 FROM (
  SELECT d.owner_id AS owner, 'problem' AS kind, d.id::text AS id, COALESCE(d.published_draft->>'title','') AS title, d.published_at AS at
   FROM problem_drafts d
   WHERE d.published_draft IS NOT NULL AND d.published_at > clock_timestamp()-make_interval(secs => $1)
     AND NOT EXISTS(SELECT 1 FROM contest_problems cp WHERE cp.problem_id=d.id)
  UNION ALL
  SELECT b.owner_id, 'post', b.id::text, COALESCE(b.published_title,''), b.published_at
   FROM blog_posts b
   WHERE b.published_title IS NOT NULL AND b.published_at > clock_timestamp()-make_interval(secs => $1)
  UNION ALL
  SELECT c.owner_id, 'contest', c.id::text, c.title, c.created_at
   FROM contests c
   WHERE c.hidden_at IS NULL AND c.created_at > clock_timestamp()-make_interval(secs => $1)
 ) x LEFT JOIN user_profiles p ON p.owner_id=x.owner
 ORDER BY x.at DESC`, window.Seconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []publication
	for rows.Next() {
		var p publication
		var age float64
		var deleted, missing bool
		if err := rows.Scan(&p.owner, &p.kind, &p.id, &p.title, &age, &p.handle, &p.registered, &deleted, &missing); err != nil {
			return nil, err
		}
		if deleted || missing {
			p.handle = ""
		}
		p.age = time.Duration(age * float64(time.Second))
		out = append(out, p)
	}
	return out, rows.Err()
}

// markAlerted records a report and tells whether this call took it: false when the subject was reported within the
// cooldown. One statement, so two runs at once cannot both report.
func (s *Store) markAlerted(ctx context.Context, subject string) (bool, error) {
	var taken bool
	err := s.Pool.QueryRow(ctx, `INSERT INTO publication_alerts(subject, alerted_at) VALUES ($1, clock_timestamp())
 ON CONFLICT (subject) DO UPDATE SET alerted_at=excluded.alerted_at
 WHERE publication_alerts.alerted_at <= clock_timestamp() - interval '`+alertCooldown+`' RETURNING true`, subject).Scan(&taken)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return taken, nil
}

func tally(b *Burst, list []publication) {
	for _, p := range list {
		switch p.kind {
		case "problem":
			b.Problems++
		case "post":
			b.Posts++
		case "contest":
			b.Contests++
		}
	}
}

func topOwners(list []publication) []Count {
	totals := map[string]*Count{}
	var order []string
	for _, p := range list {
		c, ok := totals[p.owner]
		if !ok {
			c = &Count{Handle: p.handle}
			totals[p.owner] = c
			order = append(order, p.owner)
		}
		c.Total++
	}
	top := make([]Count, 0, len(order))
	for _, o := range order {
		top = append(top, *totals[o])
	}
	sort.SliceStable(top, func(i, j int) bool { return top[i].Total > top[j].Total })
	if len(top) > maxTop {
		top = top[:maxTop]
	}
	return top
}

var jst = time.FixedZone("JST", 9*60*60)

var itemPaths = map[string]string{"problem": "/problems/", "post": "/blog/", "contest": "/contests/"}

// Message builds the text for Discord. siteURL has no trailing slash.
func (b Burst) Message(siteURL string) string {
	minutes := int(b.Window / time.Minute)
	counts := fmt.Sprintf("直近%d分: 問題 %d、記事 %d、コンテスト %d", minutes, b.Problems, b.Posts, b.Contests)
	var out strings.Builder
	if b.Site {
		out.WriteString("公開の急増（サイト全体）\n" + counts)
		if len(b.Top) > 0 {
			parts := make([]string, len(b.Top))
			for i, c := range b.Top {
				parts[i] = fmt.Sprintf("%s %d", displayName(c.Handle), c.Total)
			}
			out.WriteString("\n多いアカウント: " + strings.Join(parts, "、"))
		}
		return out.String()
	}
	out.WriteString("公開の急増\n")
	if b.Handle == "" {
		out.WriteString("ユーザーID: 退会したユーザー\n")
	} else {
		fmt.Fprintf(&out, "ユーザーID: %s（登録 %s）\n", displayName(b.Handle), b.RegisteredAt.In(jst).Format("2006-01-02 15:04 JST"))
	}
	out.WriteString(counts)
	for i, it := range b.Items {
		if i >= maxItems {
			break
		}
		fmt.Fprintf(&out, "\n- %s <%s>", QuoteTitle(it.Title), itemURL(siteURL, it))
	}
	// The command names the newest item, which finds its owner under any later handle, and is code to copy as it is.
	if len(b.Items) > 0 {
		out.WriteString("\n停止するには: `/ban target:" + itemURL(siteURL, b.Items[0]) + "`")
	}
	return out.String()
}

// displayName is the handle as code, which Discord shows as it is: a handle may have underscores, which it would read
// as emphasis. A deleted account has none.
func displayName(handle string) string {
	if handle == "" {
		return "退会したユーザー"
	}
	return "`" + handle + "`"
}

func itemURL(siteURL string, it Published) string {
	return siteURL + itemPaths[it.Kind] + it.ID
}

// QuoteTitle makes a user's title safe to show: inside an inline code span Discord renders no mention, link or
// markdown, so the title must not contain a backtick or a line break to end the span early.
func QuoteTitle(title string) string {
	runes := []rune(strings.Map(func(r rune) rune {
		switch {
		case r == '`':
			return '\''
		case unicode.IsControl(r), r == ' ', r == ' ':
			return ' '
		}
		return r
	}, title))
	if len(runes) > 80 {
		runes = runes[:80]
	}
	text := string(runes)
	if strings.TrimSpace(text) == "" {
		text = "（題名なし）"
	}
	return "`" + text + "`"
}
