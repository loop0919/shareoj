package database

import (
	"context"

	"github.com/jackc/pgx/v5"
)

type HandleChangeError struct{ RetryAfter int }

func (e *HandleChangeError) Error() string { return "handle change limit reached" }

// ConsumeHandleChange allows a burst of 3 changes, recovering one every 8 hours.
// Consume in the transaction that saves the handle, so a failed save rolls the charge back.
// The changes are counted in registration_quotas, under subjects of their own.
func ConsumeHandleChange(ctx context.Context, tx pgx.Tx, owner string) error {
	retryAfter, err := consumeRegistrationSlot(ctx, tx, "handle:"+owner, 3, 8*60*60)
	if err != nil {
		return err
	}
	if retryAfter > 0 {
		return &HandleChangeError{RetryAfter: retryAfter}
	}
	return nil
}
