package database

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Public AWS RDS Tokyo CA bundle, fetched from
// https://truststore.pki.rds.amazonaws.com/ap-northeast-1/ap-northeast-1-bundle.pem
// Refresh this bundle when changing regions or when AWS replaces its root CAs.
//
//go:embed rds-ca-bundle.pem
var rdsCAs []byte

type secretReader interface {
	GetSecretValue(context.Context, *secretsmanager.GetSecretValueInput, ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error)
}

// OpenConfigured keeps local DATABASE_URL support; deployed Lambda uses its IAM
// role to read RDS-managed credentials without putting the password in its environment.
func OpenConfigured(ctx context.Context, getenv func(string) string) (*pgxpool.Pool, error) {
	size, err := poolSize(getenv)
	if err != nil {
		return nil, err
	}
	if dsn := getenv("DATABASE_URL"); dsn != "" {
		if getenv("DATABASE_SECRET_ARN") != "" {
			return nil, errors.New("configure DATABASE_URL or DATABASE_SECRET_ARN, not both")
		}
		return open(ctx, dsn, size)
	}
	host, name, arn := getenv("DATABASE_HOST"), getenv("DATABASE_NAME"), getenv("DATABASE_SECRET_ARN")
	if host == "" || name == "" || arn == "" {
		return nil, errors.New("DATABASE_HOST, DATABASE_NAME and DATABASE_SECRET_ARN are required")
	}
	sdk, err := config.LoadDefaultConfig(ctx, config.WithRegion(getenv("AWS_REGION")))
	if err != nil {
		return nil, errors.New("cannot configure database credentials")
	}
	cfg, err := secretPoolConfig(host, name, arn, secretsmanager.NewFromConfig(sdk))
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = size
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, errors.New("cannot create database pool")
	}
	return pool, nil
}

// poolSize reads DATABASE_MAX_CONNS, the most connections one process opens. Every process of a Lambda function
// has its own pool, so the function's concurrency times this must stay under the database's max_connections
// (infra/README.md). An API process serves one request at a time and is deployed with 2.
func poolSize(getenv func(string) string) (int32, error) {
	value := getenv("DATABASE_MAX_CONNS")
	if value == "" {
		return defaultPoolSize, nil
	}
	// Digits only: a value that does not say what it means must not pick a size by accident.
	for _, r := range value {
		if r < '0' || r > '9' {
			return 0, errors.New("invalid DATABASE_MAX_CONNS")
		}
	}
	size, err := strconv.Atoi(value)
	if err != nil || size < 1 || size > 16 {
		return 0, errors.New("invalid DATABASE_MAX_CONNS")
	}
	return int32(size), nil
}

func secretPoolConfig(host, name, arn string, reader secretReader) (*pgxpool.Config, error) {
	dsn := &url.URL{Scheme: "postgres", Host: host + ":5432", Path: "/" + name, RawQuery: "sslmode=verify-full"}
	cfg, err := pgxpool.ParseConfig(dsn.String())
	if err != nil {
		return nil, errors.New("invalid database configuration")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(rdsCAs) {
		return nil, errors.New("invalid RDS CA bundle")
	}
	cfg.ConnConfig.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: host}
	cfg.ConnConfig.Fallbacks = nil
	cfg.MaxConns = defaultPoolSize
	cfg.MinConns = 0
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
	// Fetch AWSCURRENT for every new physical connection, including after rotation.
	// Existing connections remain usable and do not require extra Secrets Manager calls.
	cfg.BeforeConnect = func(ctx context.Context, conn *pgx.ConnConfig) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		result, err := reader.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(arn), VersionStage: aws.String("AWSCURRENT")})
		if err != nil || result == nil || result.SecretString == nil {
			return errors.New("cannot retrieve database credentials")
		}
		var credentials struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if json.Unmarshal([]byte(*result.SecretString), &credentials) != nil || credentials.Username == "" || credentials.Password == "" {
			return errors.New("invalid database credentials")
		}
		conn.User, conn.Password = credentials.Username, credentials.Password
		return nil
	}
	return cfg, nil
}
