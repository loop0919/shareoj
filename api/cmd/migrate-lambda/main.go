// This Lambda has no public HTTP route. The deployment role invokes it directly.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/aws/aws-lambda-go/lambda"
	"judge/api/internal/database"
)

// request is the invocation payload. Deploy dev sends {}, which migrates. {"report":"judge-code-runtimes",
// "runtimes":[...]} only reads: it lists the judge codes that name those runtimes, or any runtime when none is named,
// before a runtime is replaced by a newer version.
type request struct {
	Operation string   `json:"operation"`
	Actor     string   `json:"actor"`
	Problems  []string `json:"problems"`
	Report    string   `json:"report"`
	Runtimes  []string `json:"runtimes"`
}

type operations struct {
	judgeCodeSources         func(context.Context, []string) ([]database.JudgeCodeSource, error)
	notifyRuntimeReplacement func(context.Context, string, []string) (int, error)
	migrate                  func(context.Context) error
	judgeCodeRuntimes        func(context.Context, []string) ([]database.JudgeCodeUse, error)
}

func handle(ctx context.Context, in request, ops operations) (any, error) {
	if in.Operation != "" {
		if in.Report != "" || in.Operation != "notify-runtime-replacement" || in.Actor == "" || len(in.Problems) == 0 || len(in.Runtimes) > 0 {
			return nil, errors.New("invalid migration operation")
		}
		n, err := ops.notifyRuntimeReplacement(ctx, in.Actor, in.Problems)
		if errors.Is(err, database.ErrUnknownActor) {
			return nil, database.ErrUnknownActor
		}
		if err != nil {
			return nil, errors.New("runtime notification failed")
		}
		return map[string]int{"notified": n}, nil
	}
	if in.Actor != "" || len(in.Problems) > 0 || (in.Report == "" && len(in.Runtimes) > 0) {
		return nil, errors.New("missing operation or report")
	}
	switch in.Report {
	case "judge-code-sources":
		sources, err := ops.judgeCodeSources(ctx, in.Runtimes)
		if errors.Is(err, database.ErrNoRuntimes) || errors.Is(err, database.ErrJudgeCodeSourcesTooLarge) {
			return nil, err
		}
		if err != nil {
			return nil, errors.New("judge code source report failed")
		}
		report := map[string][]database.JudgeCodeSource{"judgeCodeSources": sources}
		if data, err := json.Marshal(report); err != nil || len(data) > 6<<20 {
			return nil, database.ErrJudgeCodeSourcesTooLarge
		}
		return report, nil
	case "":
		if err := ops.migrate(ctx); err != nil {
			return nil, errors.New("database migration failed; check connectivity and schema permissions")
		}
		return map[string]bool{"migrated": true}, nil
	case "judge-code-runtimes":
		uses, err := ops.judgeCodeRuntimes(ctx, in.Runtimes)
		if err != nil {
			return nil, errors.New("judge code runtime report failed")
		}
		return map[string][]database.JudgeCodeUse{"judgeCodeRuntimes": uses}, nil
	default:
		return nil, errors.New("unknown report")
	}
}

func invoke(ctx context.Context, in request) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 110*time.Second)
	defer cancel()
	pool, err := database.OpenConfigured(ctx, os.Getenv)
	if err != nil {
		return nil, errors.New("cannot configure migration database")
	}
	defer pool.Close()
	return handle(ctx, in, operations{
		judgeCodeSources: func(ctx context.Context, runtimes []string) ([]database.JudgeCodeSource, error) {
			return database.JudgeCodeSources(ctx, pool, runtimes)
		},
		notifyRuntimeReplacement: func(ctx context.Context, actor string, ids []string) (int, error) {
			return database.NotifyRuntimeReplacement(ctx, pool, actor, ids)
		},
		migrate: func(ctx context.Context) error { return database.Migrate(ctx, pool) },
		judgeCodeRuntimes: func(ctx context.Context, runtimes []string) ([]database.JudgeCodeUse, error) {
			return database.JudgeCodeRuntimes(ctx, pool, runtimes)
		},
	})
}

func main() { lambda.Start(invoke) }
