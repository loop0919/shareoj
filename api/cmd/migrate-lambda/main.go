// This Lambda has no public HTTP route. The deployment role invokes it directly.
package main

import (
	"context"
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
	Report   string   `json:"report"`
	Runtimes []string `json:"runtimes"`
}

type operations struct {
	migrate           func(context.Context) error
	judgeCodeRuntimes func(context.Context, []string) ([]database.JudgeCodeUse, error)
}

func handle(ctx context.Context, in request, ops operations) (any, error) {
	switch in.Report {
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
		migrate: func(ctx context.Context) error { return database.Migrate(ctx, pool) },
		judgeCodeRuntimes: func(ctx context.Context, runtimes []string) ([]database.JudgeCodeUse, error) {
			return database.JudgeCodeRuntimes(ctx, pool, runtimes)
		},
	})
}

func main() { lambda.Start(invoke) }
