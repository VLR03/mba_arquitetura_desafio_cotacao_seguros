package platform

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Port       string
	Partners   []Partner
	Tenants    []string
	Telemetry  Telemetry
	Resilience Resilience
}

// Resilience holds the policy selected in docs/sad.md.
type Resilience struct {
	PartnerTimeout   time.Duration
	FailureThreshold int
	FailureWindow    time.Duration
	OpenDuration     time.Duration
	CacheTTL         time.Duration
	RedisAddr        string
	RedisTimeout     time.Duration
}

func DefaultResilience() Resilience {
	return Resilience{
		PartnerTimeout: 2 * time.Second, FailureThreshold: 3,
		FailureWindow: 10 * time.Second, OpenDuration: 15 * time.Second,
		CacheTTL: 300 * time.Second, RedisAddr: "localhost:6379",
		RedisTimeout: 100 * time.Millisecond,
	}
}

func parseResilience(env func(string) string) (Resilience, error) {
	cfg := DefaultResilience()
	cfg.RedisAddr = text(env, "REDIS_ADDR", cfg.RedisAddr)
	ints := []struct {
		key  string
		unit time.Duration
		dst  *time.Duration
	}{
		{"PARTNER_TIMEOUT_MS", time.Millisecond, &cfg.PartnerTimeout},
		{"BREAKER_WINDOW_SECONDS", time.Second, &cfg.FailureWindow},
		{"BREAKER_OPEN_SECONDS", time.Second, &cfg.OpenDuration},
		{"CACHE_TTL_SECONDS", time.Second, &cfg.CacheTTL},
		{"REDIS_TIMEOUT_MS", time.Millisecond, &cfg.RedisTimeout},
	}
	for _, item := range ints {
		if raw := env(item.key); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 32)
			if err != nil || n <= 0 {
				return Resilience{}, fmt.Errorf("%s: must be a positive integer", item.key)
			}
			*item.dst = time.Duration(n) * item.unit
		}
	}
	if raw := env("BREAKER_FAILURE_THRESHOLD"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return Resilience{}, fmt.Errorf("BREAKER_FAILURE_THRESHOLD: must be a positive integer")
		}
		cfg.FailureThreshold = n
	}
	if cfg.CacheTTL > 24*time.Hour {
		return Resilience{}, fmt.Errorf("CACHE_TTL_SECONDS: cannot exceed 86400")
	}
	return cfg, nil
}

type Partner struct {
	Name    string
	BaseURL string
}

type Telemetry struct {
	ServiceName string
	Endpoint    string
	Enabled     bool
}

const defaultEndpoints = "partner-slow=http://localhost:9001," +
	"partner-flaky=http://localhost:9002," +
	"partner-degrading=http://localhost:9003"

const defaultTenants = "corretora-a,corretora-b"

const defaultCollector = "http://localhost:4317"

const defaultServiceName = "quotation-api"

func LoadConfig(env func(string) string) (Config, error) {
	cfg := Config{Port: text(env, "PORT", "8080")}

	var err error
	if cfg.Partners, err = parsePartners(text(env, "PARTNER_ENDPOINTS", defaultEndpoints)); err != nil {
		return Config{}, err
	}
	if cfg.Tenants, err = parseTenants(text(env, "TENANTS", defaultTenants)); err != nil {
		return Config{}, err
	}
	if cfg.Telemetry, err = parseTelemetry(env); err != nil {
		return Config{}, err
	}
	if cfg.Resilience, err = parseResilience(env); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func parseTelemetry(env func(string) string) (Telemetry, error) {
	telemetry := Telemetry{
		ServiceName: text(env, "OTEL_SERVICE_NAME", defaultServiceName),
		Endpoint:    strings.TrimSpace(text(env, "OTEL_EXPORTER_OTLP_ENDPOINT", defaultCollector)),
	}

	switch disabled := strings.ToLower(strings.TrimSpace(env("OTEL_SDK_DISABLED"))); disabled {
	case "", "false":
		telemetry.Enabled = true
	case "true":
		return Telemetry{Enabled: false}, nil
	default:
		return Telemetry{}, fmt.Errorf("OTEL_SDK_DISABLED: %q is neither true nor false", disabled)
	}

	if u, err := url.Parse(telemetry.Endpoint); err != nil || u.Scheme == "" || u.Host == "" {
		return Telemetry{}, fmt.Errorf("OTEL_EXPORTER_OTLP_ENDPOINT: %q is not an absolute URL", telemetry.Endpoint)
	}
	return telemetry, nil
}

func parsePartners(raw string) ([]Partner, error) {
	var partners []Partner
	seen := map[string]bool{}

	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}

		name, endpoint, found := strings.Cut(item, "=")
		name, endpoint = strings.TrimSpace(name), strings.TrimSpace(endpoint)
		if !found || name == "" || endpoint == "" {
			return nil, fmt.Errorf("PARTNER_ENDPOINTS: %q is not in the name=url format", item)
		}

		if u, err := url.Parse(endpoint); err != nil || u.Scheme == "" || u.Host == "" {
			return nil, fmt.Errorf("PARTNER_ENDPOINTS: %q is not an absolute URL", endpoint)
		}
		if seen[name] {
			return nil, fmt.Errorf("PARTNER_ENDPOINTS: partner %q is repeated", name)
		}

		seen[name] = true
		partners = append(partners, Partner{Name: name, BaseURL: strings.TrimRight(endpoint, "/")})
	}

	if len(partners) == 0 {
		return nil, fmt.Errorf("PARTNER_ENDPOINTS: at least one partner is required")
	}
	return partners, nil
}

func parseTenants(raw string) ([]string, error) {
	var tenants []string
	for _, t := range strings.Split(raw, ",") {
		if t = strings.TrimSpace(t); t != "" {
			tenants = append(tenants, t)
		}
	}
	if len(tenants) == 0 {
		return nil, fmt.Errorf("TENANTS: at least one broker is required")
	}
	return tenants, nil
}

func Environment() func(string) string { return os.Getenv }

func text(env func(string) string, key, fallback string) string {
	if v := env(key); v != "" {
		return v
	}
	return fallback
}
