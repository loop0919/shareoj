// judge-bridge dispatches the durable DB outbox, applies SQS results and keeps
// the EC2 judge pool sized for contests. The judge hosts have no database credentials.
package main

import (
	"context"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	lambdasvc "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"judge/api/internal/database"
	"judge/api/internal/moderation"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	ctx := context.Background()
	db, err := database.OpenConfigured(ctx, os.Getenv)
	if err != nil {
		panic("database configuration unavailable")
	}
	sdk, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		panic("AWS configuration unavailable")
	}
	b := bridge{db: db, objects: s3.NewFromConfig(sdk), queue: sqs.NewFromConfig(sdk), bucket: os.Getenv("JUDGE_JOB_BUCKET"), queueURL: os.Getenv("JUDGE_REQUEST_QUEUE_URL"), runtime: os.Getenv("JUDGE_RUNTIME_DIGEST"),
		previous: os.Getenv("JUDGE_PREVIOUS_RUNTIME_DIGEST"), enabled: os.Getenv("JUDGE_ENABLED_RUNTIMES"), paused: os.Getenv("JUDGE_DISPATCH_PAUSED") == "true"}
	if os.Getenv("JUDGE_CAPACITY_ENABLED") == "true" {
		minimum, err := strconv.Atoi(os.Getenv("JUDGE_BURST_MIN_PARTICIPANTS"))
		if err != nil || minimum < 1 || os.Getenv("JUDGE_POOL") == "" {
			panic("capacity configuration invalid")
		}
		defaultHosts, err := strconv.Atoi(os.Getenv("JUDGE_CONTEST_DEFAULT_HOSTS"))
		if err != nil || defaultHosts < 1 {
			panic("capacity configuration invalid")
		}
		b.capacity = &capacity{fleet: ec2Fleet{client: ec2.NewFromConfig(sdk), pool: os.Getenv("JUDGE_POOL")}, minParticipants: minimum, defaultHosts: defaultHosts}
	}
	if function := os.Getenv("PUBLICATION_ALERT_FUNCTION"); function != "" {
		minutes := func(name string) time.Duration { return time.Duration(envCount(name)) * time.Minute }
		b.alerts = lambdaAlerter{client: lambdasvc.NewFromConfig(sdk), function: function}
		b.bursts = moderation.BurstConfig{AccountCount: envCount("PUBLICATION_ALERT_ACCOUNT_COUNT"), AccountWindow: minutes("PUBLICATION_ALERT_ACCOUNT_MINUTES"),
			SiteCount: envCount("PUBLICATION_ALERT_SITE_COUNT"), SiteWindow: minutes("PUBLICATION_ALERT_SITE_MINUTES")}
		b.siteURL = strings.TrimRight(os.Getenv("PUBLIC_SITE_URL"), "/")
	}
	lambda.Start(b.handle)
}
