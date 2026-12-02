package database

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

type fakeSecrets struct {
	value string
	err   error
	calls int
}

func (f *fakeSecrets) GetSecretValue(_ context.Context, in *secretsmanager.GetSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
	f.calls++
	if aws.ToString(in.SecretId) != "secret-arn" || aws.ToString(in.VersionStage) != "AWSCURRENT" {
		return nil, errors.New("unexpected secret request")
	}
	return &secretsmanager.GetSecretValueOutput{SecretString: aws.String(f.value)}, f.err
}
func TestRotatedDatabaseCredentialsAndTLS(t *testing.T) {
	reader := &fakeSecrets{value: `{"username":"db_user","password":"before"}`}
	cfg, err := secretPoolConfig("db.example", "openoj", "secret-arn", reader)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ConnConfig.TLSConfig == nil || cfg.ConnConfig.TLSConfig.InsecureSkipVerify || cfg.ConnConfig.TLSConfig.ServerName != "db.example" || cfg.ConnConfig.TLSConfig.RootCAs == nil || len(cfg.ConnConfig.Fallbacks) != 0 {
		t.Fatal("database TLS must verify the RDS host without plaintext fallback")
	}
	conn := cfg.ConnConfig.Copy()
	if err := cfg.BeforeConnect(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	if conn.User != "db_user" || conn.Password != "before" {
		t.Fatal("initial credentials missing")
	}
	reader.value = `{"username":"db_user","password":"after"}`
	conn = cfg.ConnConfig.Copy()
	if err := cfg.BeforeConnect(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	if conn.Password != "after" || reader.calls != 2 {
		t.Fatal("new connections must use rotated credentials")
	}
}
func TestDatabaseSecretErrorsAreRedacted(t *testing.T) {
	for _, reader := range []*fakeSecrets{{value: "private-bad-json"}, {value: `{}`}, {err: errors.New("private-provider-details")}} {
		cfg, err := secretPoolConfig("db.example", "openoj", "secret-arn", reader)
		if err != nil {
			t.Fatal(err)
		}
		err = cfg.BeforeConnect(context.Background(), cfg.ConnConfig.Copy())
		if err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("expected redacted error, got %v", err)
		}
	}
}

func TestPoolSizeComesFromTheEnvironment(t *testing.T) {
	env := func(value string) func(string) string {
		return func(name string) string {
			if name == "DATABASE_MAX_CONNS" {
				return value
			}
			return ""
		}
	}
	for value, want := range map[string]int32{"": 4, "1": 1, "2": 2, "16": 16} {
		if got, err := poolSize(env(value)); err != nil || got != want {
			t.Fatalf("DATABASE_MAX_CONNS=%q: got %d, %v; want %d", value, got, err, want)
		}
	}
	// A typo must not fall back to the default silently: the limits in infra/api assume the configured size.
	for _, value := range []string{"0", "17", "x", "2 ", "-1", "2.0", "+2"} {
		if _, err := poolSize(env(value)); err == nil || err.Error() != "invalid DATABASE_MAX_CONNS" {
			t.Fatalf("DATABASE_MAX_CONNS=%q: got %v; want invalid DATABASE_MAX_CONNS", value, err)
		}
	}
}

func TestOpenConfiguredRefusesAnInvalidPoolSize(t *testing.T) {
	_, err := OpenConfigured(context.Background(), func(name string) string {
		return map[string]string{"DATABASE_URL": "postgres://localhost/none", "DATABASE_MAX_CONNS": "many"}[name]
	})
	if err == nil || err.Error() != "invalid DATABASE_MAX_CONNS" {
		t.Fatalf("got %v", err)
	}
}
