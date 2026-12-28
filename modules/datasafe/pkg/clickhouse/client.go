package clickhouse

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	EnvURL      = "JM_SQL_AUDIT_CLICKHOUSE_URL"
	EnvDatabase = "JM_SQL_AUDIT_CLICKHOUSE_DATABASE"
	EnvUser     = "JM_SQL_AUDIT_CLICKHOUSE_USER"
	EnvPassword = "JM_SQL_AUDIT_CLICKHOUSE_PASSWORD"
)

var identifierPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var (
	runtimeConfigMu  sync.RWMutex
	runtimeConfig    Config
	runtimeConfigSet bool
)

type Config struct {
	URL      string
	Database string
	Username string
	Password string
	Timeout  time.Duration
}

func ConfigFromEnv() Config {
	return Config{
		URL:      strings.TrimSpace(os.Getenv(EnvURL)),
		Database: envDefault(EnvDatabase, "jm_audit"),
		Username: envDefault(EnvUser, "jm_audit"),
		Password: os.Getenv(EnvPassword),
		Timeout:  10 * time.Second,
	}
}

func (c Config) Enabled() bool {
	return strings.TrimSpace(c.URL) != ""
}

func SetRuntimeConfig(config Config) {
	runtimeConfigMu.Lock()
	defer runtimeConfigMu.Unlock()
	runtimeConfig = config
	runtimeConfigSet = true
}

func ActiveConfig() Config {
	runtimeConfigMu.RLock()
	defer runtimeConfigMu.RUnlock()
	if runtimeConfigSet {
		return runtimeConfig
	}
	return ConfigFromEnv()
}

func ResetRuntimeConfigForTest() {
	runtimeConfigMu.Lock()
	defer runtimeConfigMu.Unlock()
	runtimeConfig = Config{}
	runtimeConfigSet = false
}

func (c Config) Validate() error {
	if !c.Enabled() {
		return nil
	}
	parsed, err := url.Parse(c.URL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return fmt.Errorf("%s must be an absolute HTTP URL", EnvURL)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("%s only supports http or https", EnvURL)
	}
	if !identifierPattern.MatchString(c.Database) {
		return fmt.Errorf("%s contains an invalid database identifier", EnvDatabase)
	}
	return nil
}

type Client struct {
	baseURL  *url.URL
	database string
	username string
	password string
	http     *http.Client
}

func New(config Config) (*Client, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if !config.Enabled() {
		return nil, nil
	}
	baseURL, err := url.Parse(strings.TrimRight(config.URL, "/"))
	if err != nil {
		return nil, err
	}
	timeout := config.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 64
	transport.MaxIdleConnsPerHost = 32
	transport.IdleConnTimeout = 90 * time.Second
	return &Client{
		baseURL: baseURL, database: config.Database,
		username: config.Username, password: config.Password,
		http: &http.Client{Timeout: timeout, Transport: transport},
	}, nil
}

func (c *Client) Database() string {
	if c == nil {
		return ""
	}
	return c.database
}

func (c *Client) Table(name string) (string, error) {
	if c == nil {
		return "", fmt.Errorf("ClickHouse audit client is not configured")
	}
	if !identifierPattern.MatchString(name) {
		return "", fmt.Errorf("invalid ClickHouse table identifier %q", name)
	}
	return "`" + c.database + "`.`" + name + "`", nil
}

// EnsureDatabase creates the configured audit database when it is absent.
// Existing databases are detected first so a restricted audit account does
// not need CREATE DATABASE privilege merely to start the service.
func (c *Client) EnsureDatabase(ctx context.Context) error {
	if c == nil {
		return fmt.Errorf("ClickHouse audit client is not configured")
	}
	if !identifierPattern.MatchString(c.database) {
		return fmt.Errorf("%s contains an invalid database identifier", EnvDatabase)
	}
	payload, err := c.Query(ctx,
		"SELECT count() FROM system.databases WHERE name = {database:String} FORMAT TabSeparated",
		map[string]string{"database": c.database},
	)
	if err != nil {
		return fmt.Errorf("check ClickHouse audit database %q: %w", c.database, err)
	}
	switch strings.TrimSpace(string(payload)) {
	case "1":
		return nil
	case "0":
		if err := c.Exec(ctx, "CREATE DATABASE IF NOT EXISTS `"+c.database+"`", nil, nil); err != nil {
			return fmt.Errorf("create ClickHouse audit database %q: %w", c.database, err)
		}
		return nil
	default:
		return fmt.Errorf("unexpected ClickHouse database existence response %q", strings.TrimSpace(string(payload)))
	}
}

func (c *Client) Ping(ctx context.Context) error {
	body, err := c.Query(ctx, "SELECT 1 FORMAT TabSeparated", nil)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(body)) != "1" {
		return fmt.Errorf("unexpected ClickHouse ping response")
	}
	return nil
}

func (c *Client) Exec(ctx context.Context, query string, params map[string]string, body []byte) error {
	_, err := c.do(ctx, query, params, body)
	return err
}

func (c *Client) Query(ctx context.Context, query string, params map[string]string) ([]byte, error) {
	return c.do(ctx, query, params, nil)
}

func (c *Client) InsertJSONEachRow(ctx context.Context, table string, params map[string]string, rows []byte) error {
	qualified, err := c.Table(table)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(rows)) == 0 {
		return nil
	}
	_, err = c.do(ctx, "INSERT INTO "+qualified+" FORMAT JSONEachRow", params, rows, map[string]string{
		"async_insert":                           "1",
		"wait_for_async_insert":                  "1",
		"async_insert_busy_timeout_ms":           "20",
		"async_insert_use_adaptive_busy_timeout": "0",
		"async_insert_max_data_size":             "10485760",
	})
	return err
}

func (c *Client) do(ctx context.Context, query string, params map[string]string, body []byte, settings ...map[string]string) ([]byte, error) {
	if c == nil {
		return nil, fmt.Errorf("ClickHouse client is not configured")
	}
	endpoint := *c.baseURL
	values := endpoint.Query()
	values.Set("query", query)
	for name, value := range params {
		values.Set("param_"+name, value)
	}
	for _, group := range settings {
		for name, value := range group {
			values.Set(name, value)
		}
	}
	endpoint.RawQuery = values.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if c.username != "" {
		request.Header.Set("X-ClickHouse-User", c.username)
	}
	if c.password != "" {
		request.Header.Set("X-ClickHouse-Key", c.password)
	}
	if len(body) != 0 {
		request.Header.Set("Content-Type", "application/x-ndjson")
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("ClickHouse request failed: %w", err)
	}
	defer response.Body.Close()
	payload, readErr := io.ReadAll(io.LimitReader(response.Body, 64<<20))
	if readErr != nil {
		return nil, fmt.Errorf("read ClickHouse response: %w", readErr)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message := strings.TrimSpace(string(payload))
		if len(message) > 2048 {
			message = message[:2048]
		}
		return nil, fmt.Errorf("ClickHouse HTTP %d: %s", response.StatusCode, message)
	}
	return payload, nil
}

func envDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}
