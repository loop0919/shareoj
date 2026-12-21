package submissions

import (
	"context"
	"errors"
	"math/big"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Embed exposes just what a code block displays. Only public runs have a detail link.
type Embed struct {
	Runtime   string   `json:"runtime"`
	Source    string   `json:"source"`
	Verdict   string   `json:"verdict"`
	CPUTimeMS *float64 `json:"cpuTimeMs,omitempty"`
	ProblemID string   `json:"problemId,omitempty"`
	ContestID string   `json:"contestId,omitempty"`
}

func (s *Store) Embed(ctx context.Context, id, editorial string) (Embed, error) {
	run, err := s.VisibleGet(ctx, id, "")
	if err == nil {
		return embed(run, true), nil
	}
	if editorial == "" || !errors.Is(err, pgx.ErrNoRows) {
		return Embed{}, err
	}

	// Read the published text and the run in one snapshot. A caller-supplied problem ID alone
	// never grants access. During a contest only runs from before the start are eligible,
	// and even those wait for the end and the editorial's release.
	var text *string
	run, err = scan(s.Pool.QueryRow(ctx, `SELECT `+columns+`,(
 SELECT p.published_draft->>'editorial' FROM problem_drafts p
 WHERE p.id=$2 AND p.published_draft IS NOT NULL
 AND COALESCE(featured_reveal_at(p.id),'-infinity')<=statement_timestamp())
 FROM submissions WHERE id=$1 AND problem_id=$2
 AND NOT COALESCE((job->>'easyTest')::boolean,false)
 AND NOT COALESCE((job->>'generate')::boolean,false)
 AND NOT COALESCE((job->>'validate')::boolean,false)
 AND ((contest_id IS NULL AND COALESCE((job->>'privateDraft')::boolean,false))
 OR EXISTS (SELECT 1 FROM contests c WHERE c.id=submissions.contest_id AND c.hidden_at IS NULL
 AND submissions.created_at<c.starts_at AND c.ends_at<=statement_timestamp()))`+submitterActive, id, editorial), &text)
	if err != nil {
		return Embed{}, err
	}
	if text == nil || !mentionsSubmission(*text, id) {
		return Embed{}, pgx.ErrNoRows
	}
	return embed(run, false), nil
}

func embed(run Submission, public bool) Embed {
	e := Embed{Source: run.Source, Runtime: run.Runtime, Verdict: "WJ"}
	if public {
		e.ProblemID, e.ContestID = run.ProblemID, run.ContestID
	}
	if run.Result != nil {
		e.Verdict, e.CPUTimeMS = run.Result.Verdict, run.Result.CPUTimeMS
	}
	return e
}

// Match web/shared/utils/short-id.ts. Go's base 62 orders upper and lower case differently.
func shortSubmissionID(id string) string {
	n, _ := new(big.Int).SetString(strings.ReplaceAll(id, "-", ""), 16)
	const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	var buf [22]byte
	var digit big.Int
	for i := len(buf) - 1; i >= 0; i-- {
		n.QuoRem(n, big.NewInt(62), &digit)
		buf[i] = digits[digit.Int64()]
	}
	return string(buf[:])
}

var submissionLine = regexp.MustCompile(`^::submission[ \t]+([^ \t]+)([ \t]|$)`)

// Like the Markdown block rule, only an explicit directive in column one counts.
// Examples in fenced code, display math and HTML comments must not publish a run.
func mentionsSubmission(text, id string) bool {
	short := shortSubmissionID(id)
	var fence string
	for line := range strings.SplitSeq(strings.ReplaceAll(text, "\r", "\n"), "\n") {
		trim := strings.TrimRight(line, " \t")
		if fence == "-->" {
			if strings.Contains(line, fence) {
				fence = ""
			}
			continue
		}
		if fence == "$$" {
			if strings.HasSuffix(trim, fence) {
				fence = ""
			}
			continue
		}
		// Four spaces or a tab start an indented code block. A fence there
		// neither starts a new fenced block nor closes an existing one.
		trim = strings.TrimLeft(trim, " ")
		if strings.HasPrefix(line, "    ") {
			continue
		}
		if fence != "" {
			if strings.HasPrefix(trim, fence) && strings.TrimLeft(trim, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		switch {
		case strings.HasPrefix(trim, "```"), strings.HasPrefix(trim, "~~~"):
			fence = trim[:len(trim)-len(strings.TrimLeft(trim, trim[:1]))]
		case strings.HasPrefix(trim, "<!--") && !strings.Contains(trim, "-->"):
			fence = "-->"
		case strings.HasPrefix(trim, "$$") && !strings.HasSuffix(trim[2:], "$$"):
			fence = "$$"
		default:
			if m := submissionLine.FindStringSubmatch(line); m != nil && (m[1] == id || m[1] == short) {
				return true
			}
		}
	}
	return false
}
