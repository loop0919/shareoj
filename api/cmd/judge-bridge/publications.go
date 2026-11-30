package main

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	lambdasvc "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"

	"judge/api/internal/moderation"
)

// alerter sends a message to the operator's Discord channel.
type alerter interface {
	Alert(ctx context.Context, content string) error
}

// lambdaAlerter asks the notification Lambda to post the message. The invocation is asynchronous, so Lambda retries it.
type lambdaAlerter struct {
	client   *lambdasvc.Client
	function string
}

func (a lambdaAlerter) Alert(ctx context.Context, content string) error {
	payload, err := json.Marshal(struct {
		Kind    string `json:"kind"`
		Content string `json:"content"`
	}{"message", content})
	if err != nil {
		return err
	}
	_, err = a.client.Invoke(ctx, &lambdasvc.InvokeInput{
		FunctionName: aws.String(a.function), InvocationType: lambdatypes.InvocationTypeEvent, Payload: payload,
	})
	return err
}

// envCount reads a non-negative whole number; anything else counts as 0, which turns the check off.
func envCount(name string) int {
	n, err := strconv.Atoi(os.Getenv(name))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// publicationWatchTimeout bounds a run of watchPublications, so that a slow database or Lambda cannot hold the bridge.
// publicationUnmarkTimeout bounds forgetting a report that could not be sent, which may come after the run's deadline.
var (
	publicationWatchTimeout  = 10 * time.Second
	publicationUnmarkTimeout = 5 * time.Second
)

// watchPublications reports publication bursts. A failure is only logged: it must not change what handle returns,
// and its event name is not "failure" so that it does not count as a platform error.
func (b bridge) watchPublications(ctx context.Context) {
	if b.alerts == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, publicationWatchTimeout)
	defer cancel()
	store := &moderation.Store{Pool: b.db}
	// After a failure, Bursts still returns those it recorded before, which are sent.
	bursts, err := store.Bursts(ctx, b.bursts)
	if err != nil {
		observe("publication_watch_failed", "", "", "", "", "stage", "query")
	}
	for _, burst := range bursts {
		// The message holds user-written titles, so only the failure is logged.
		if err := b.alerts.Alert(ctx, burst.Message(b.siteURL)); err != nil {
			observe("publication_watch_failed", "", "", "", "", "stage", "alert")
			// Forgetting the report lets the next run send it.
			unmark, cancelUnmark := context.WithTimeout(context.WithoutCancel(ctx), publicationUnmarkTimeout)
			if err := store.Unmark(unmark, burst); err != nil {
				observe("publication_watch_failed", "", "", "", "", "stage", "unmark")
			}
			cancelUnmark()
		}
	}
}
