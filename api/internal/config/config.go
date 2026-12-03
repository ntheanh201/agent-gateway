// Package config loads and validates the process environment.
package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Config is the fully validated runtime configuration.
type Config struct {
	NodeEnv  string
	Port     int
	Host     string
	LogLevel string

	StaticDir string
	GitCommit string

	SessionSecret string
	IronSecret    string

	DatabaseURL string
	CORSOrigin  string

	OIDCIssuerURL    string
	OIDCClientID     string
	OIDCClientSecret string

	AWSRegion string
	// AWS credentials are optional; when empty the AWS SDK default credential
	// chain is used (Pod Identity, IRSA, instance profile, ...).
	AWSAccessKeyID       string
	AWSSecretAccessKey   string
	AWSEndpointURLS3     string
	EnableAWSRDSCABundle bool

	S3BucketName       string
	S3AutoCreateBucket bool

	TaskProcessIntervalMS int
	MaxToolRoundtrips     int

	AWSSESFrom             string
	AWSSESConfigurationSet string
	ResendAPIKey           string
	ResendFrom             string

	WebhookPolicyAllowInternal []string
}

// IsDevelopment reports whether the process runs in development mode.
func (c *Config) IsDevelopment() bool { return c.NodeEnv == "development" }

// IsProduction reports whether the process runs in production mode.
func (c *Config) IsProduction() bool { return c.NodeEnv == "production" }

func (c *Config) IsTest() bool { return c.NodeEnv == "test" }

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

func required(key string) (string, error) {
	v, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(v) == "" {
		return "", fmt.Errorf("%s: Required", key)
	}
	return v, nil
}

func minLen(key, v string, n int) error {
	if len(v) < n {
		return fmt.Errorf("%s: String must contain at least %d character(s)", key, n)
	}
	return nil
}

func parseURL(key, v string) error {
	u, err := url.Parse(v)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("%s: Invalid url", key)
	}
	return nil
}

func parseInt(key, v string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0, fmt.Errorf("%s: Expected number, received string", key)
	}
	return n, nil
}

// Load reads the environment, validates it and returns the configuration.
func Load() (*Config, error) {
	c := &Config{}
	var errs []string
	add := func(err error) {
		if err != nil {
			errs = append(errs, err.Error())
		}
	}

	c.NodeEnv = env("NODE_ENV", "development")
	switch c.NodeEnv {
	case "development", "production", "test":
	default:
		add(fmt.Errorf("NODE_ENV: Invalid enum value. Expected 'development' | 'production' | 'test', received '%s'", c.NodeEnv))
	}

	var err error
	if c.Port, err = parseInt("PORT", env("PORT", "3000")); err != nil {
		add(err)
	}
	c.Host = env("HOST", "0.0.0.0")

	c.LogLevel = env("LOG_LEVEL", "info")
	switch c.LogLevel {
	case "fatal", "error", "warn", "info", "debug", "trace":
	default:
		add(fmt.Errorf("LOG_LEVEL: Invalid enum value. Expected 'fatal' | 'error' | 'warn' | 'info' | 'debug' | 'trace', received '%s'", c.LogLevel))
	}

	c.StaticDir = env("STATIC_DIR", "/app/static")
	if c.StaticDir == "" {
		add(fmt.Errorf("STATIC_DIR: String must contain at least 1 character(s)"))
	}
	c.GitCommit = env("GIT_COMMIT", "HEAD")

	if c.SessionSecret, err = required("SESSION_SECRET"); err != nil {
		add(err)
	} else {
		add(minLen("SESSION_SECRET", c.SessionSecret, 32))
	}

	c.IronSecret = env("IRON_SECRET", "your-32-character-secret-key-here-change-this")
	add(minLen("IRON_SECRET", c.IronSecret, 32))

	c.DatabaseURL = env("DATABASE_URL", "postgresql://postgres:password@localhost:5432/mcp_relay")
	add(parseURL("DATABASE_URL", c.DatabaseURL))

	c.CORSOrigin = env("CORS_ORIGIN", "http://localhost:5173")

	if c.OIDCIssuerURL, err = required("OIDC_ISSUER_URL"); err != nil {
		add(err)
	} else {
		add(parseURL("OIDC_ISSUER_URL", c.OIDCIssuerURL))
	}
	if c.OIDCClientID, err = required("OIDC_CLIENT_ID"); err != nil {
		add(err)
	}
	if c.OIDCClientSecret, err = required("OIDC_CLIENT_SECRET"); err != nil {
		add(err)
	}

	c.AWSAccessKeyID = strings.TrimSpace(env("AWS_ACCESS_KEY_ID", ""))
	c.AWSSecretAccessKey = strings.TrimSpace(env("AWS_SECRET_ACCESS_KEY", ""))
	c.AWSRegion = env("AWS_REGION", "us-east-1")
	c.AWSEndpointURLS3 = strings.TrimSpace(env("AWS_ENDPOINT_URL_S3", ""))
	c.EnableAWSRDSCABundle = env("ENABLE_AWS_RDS_CA_BUNDLE", "0") != "0"

	c.S3BucketName = env("S3_BUCKET_NAME", "mcp-relay-assets")
	c.S3AutoCreateBucket = env("S3_AUTO_CREATE_BUCKET", "true") == "true"

	if c.TaskProcessIntervalMS, err = parseInt("TASK_PROCESS_INTERVAL_MS", env("TASK_PROCESS_INTERVAL_MS", "5000")); err != nil {
		add(err)
	}
	if c.MaxToolRoundtrips, err = parseInt("MAX_TOOL_ROUNDTRIPS", env("MAX_TOOL_ROUNDTRIPS", "5")); err != nil {
		add(err)
	}

	c.AWSSESFrom = strings.TrimSpace(env("AWS_SES_FROM", ""))
	c.AWSSESConfigurationSet = strings.TrimSpace(env("AWS_SES_CONFIGURATION_SET", ""))
	c.ResendAPIKey = strings.TrimSpace(env("RESEND_API_KEY", ""))
	c.ResendFrom = strings.TrimSpace(env("RESEND_FROM", ""))
	if c.AWSSESFrom != "" && !strings.Contains(c.AWSSESFrom, "@") {
		add(fmt.Errorf("AWS_SES_FROM: Invalid email"))
	}
	if c.ResendFrom != "" && !strings.Contains(c.ResendFrom, "@") {
		add(fmt.Errorf("RESEND_FROM: Invalid email"))
	}

	rawInternal := env("WEBHOOK_POLICY_ALLOW_INTERNAL", "")
	for _, s := range strings.Split(rawInternal, ",") {
		if s = strings.TrimSpace(s); s != "" {
			c.WebhookPolicyAllowInternal = append(c.WebhookPolicyAllowInternal, s)
		}
	}

	if len(errs) > 0 {
		return nil, fmt.Errorf("invalid environment variables:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return c, nil
}

// CORSOrigins returns the list of allowed CORS origins.
func (c *Config) CORSOrigins() []string {
	return []string{c.CORSOrigin, "http://localhost:6274"}
}

// SessionMaxAge is the session/cookie lifetime (7 days).
func (c *Config) SessionMaxAge() int {
	return 1000 * 60 * 60 * 24 * 7
}
