package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	HTTPAddr        string
	ShutdownTimeout time.Duration
	Postgres        PostgresConfig
}
type PostgresConfig struct {
	DSN             string
	MaxConns        int
	MinConns        int
	MaxConnLifetime time.Duration
	ConnectTimeout  time.Duration
}

type envReader struct {
	errs []error
}

func (r *envReader) str(key, def string) string {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	return v
}

func (r *envReader) int(key string, def int) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	d, err := strconv.ParseInt(v, 10, 0)
	if err != nil {
		r.errs = append(r.errs, fmt.Errorf("%s: %w", key, err))
		return def
	}
	return int(d)
}

func (r *envReader) duration(key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		r.errs = append(r.errs, fmt.Errorf("%s: %w", key, err))
		return def
	}
	return d
}

func (r *envReader) postgresDSN() string {
	host := r.str("POSTGRES_HOST", "127.0.0.1")
	port := r.int("POSTGRES_PORT", 5432)
	if port < 1 || port > 65535 {
		r.errs = append(r.errs, errors.New("POSTGRES_PORT must be between 1 and 65535"))
	}

	user := r.str("POSTGRES_USER", "wallet")
	password := r.str("POSTGRES_PASSWORD", "")
	if password == "" {
		r.errs = append(r.errs, errors.New("POSTGRES_PASSWORD is required"))
	}

	database := r.str("POSTGRES_DB", "wallet")
	query := url.Values{}
	query.Set("sslmode", r.str("POSTGRES_SSLMODE", "disable"))
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, password),
		Host:     net.JoinHostPort(host, strconv.Itoa(port)),
		Path:     "/" + database,
		RawPath:  "/" + url.PathEscape(database),
		RawQuery: query.Encode(),
	}
	return dsn.String()
}

func Load(filename string) (*Config, error) {
	if err := godotenv.Load(filename); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("cannot load %s", filename)
	}
	var r envReader
	cfg := Config{
		HTTPAddr:        r.str("HTTP_ADDR", ":8080"),
		ShutdownTimeout: r.duration("SHUTDOWN_TIMEOUT", 15*time.Second),
		Postgres: PostgresConfig{
			DSN:             r.postgresDSN(),
			MaxConns:        r.int("POSTGRES_MAX_CONNS", 10),
			MinConns:        r.int("POSTGRES_MIN_CONNS", 2),
			MaxConnLifetime: r.duration("POSTGRES_MAX_CONN_LIFETIME", 30*time.Minute),
			ConnectTimeout:  r.duration("POSTGRES_CONNECT_TIMEOUT", 5*time.Second),
		},
	}
	if err := errors.Join(r.errs...); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validate config: %w", err)
	}
	return &cfg, nil
}

func (c *Config) Validate() error {
	var errs []error

	if c.HTTPAddr == "" {
		errs = append(errs, errors.New("HTTP_ADDR is required"))
	}

	if c.ShutdownTimeout <= 0 {
		errs = append(errs, errors.New("SHUTDOWN_TIMEOUT must be positive"))
	}

	if c.Postgres.MaxConns <= 0 {
		errs = append(errs, errors.New("POSTGRES_MAX_CONNS must be positive"))
	}

	if c.Postgres.MinConns < 0 {
		errs = append(errs, errors.New("POSTGRES_MIN_CONNS must be non-negative"))
	}

	if c.Postgres.MaxConns < c.Postgres.MinConns {
		errs = append(errs, errors.New("POSTGRES_MAX_CONNS less than POSTGRES_MIN_CONNS"))
	}

	if c.Postgres.MaxConnLifetime <= 0 {
		errs = append(errs, errors.New("POSTGRES_MAX_CONN_LIFETIME is less or equal than 0 seconds"))
	}

	if c.Postgres.ConnectTimeout <= 0 {
		errs = append(errs, errors.New("POSTGRES_CONNECT_TIMEOUT is less or equal than 0 seconds"))
	}

	return errors.Join(errs...)
}
