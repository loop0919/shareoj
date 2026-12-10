// Package testdb gives tests the PostgreSQL server that TEST_DATABASE_URL names.
package testdb

import (
	"os"
	"testing"
)

// URL returns TEST_DATABASE_URL. Without it the test is skipped, so that go test runs without a
// database server. When REQUIRE_TEST_DATABASE is set, as CI sets it, the test fails instead: a run
// that lost its server must not pass with every database test skipped.
func URL(tb testing.TB) string {
	tb.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn != "" {
		return dsn
	}
	if os.Getenv("REQUIRE_TEST_DATABASE") != "" {
		tb.Fatal("TEST_DATABASE_URL is required: REQUIRE_TEST_DATABASE is set")
	}
	tb.Skip("TEST_DATABASE_URL required")
	return ""
}
