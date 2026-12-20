package platform

import (
	"testing"
	"time"
)

func TestResilienceDefaultsAndOverrides(t *testing.T) {
	cfg, err := LoadConfig(env(nil))
	if err != nil || cfg.Resilience != DefaultResilience() {
		t.Fatalf("defaults: %+v %v", cfg.Resilience, err)
	}
	cfg, err = LoadConfig(env(map[string]string{"CACHE_TTL_SECONDS": "60", "REDIS_ADDR": "redis:6379", "BREAKER_OPEN_SECONDS": "20", "PARTNER_TIMEOUT_MS": "1800", "BREAKER_WINDOW_SECONDS": "12", "BREAKER_FAILURE_THRESHOLD": "4", "REDIS_TIMEOUT_MS": "50"}))
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Resilience
	if p.CacheTTL != time.Minute || p.RedisAddr != "redis:6379" || p.OpenDuration != 20*time.Second || p.PartnerTimeout != 1800*time.Millisecond || p.FailureWindow != 12*time.Second || p.FailureThreshold != 4 || p.RedisTimeout != 50*time.Millisecond {
		t.Fatalf("overrides: %+v", p)
	}
}

func TestResilienceRejectsInvalidParameters(t *testing.T) {
	for k, v := range map[string]string{"CACHE_TTL_SECONDS": "86401", "PARTNER_TIMEOUT_MS": "0", "BREAKER_OPEN_SECONDS": "-1", "BREAKER_WINDOW_SECONDS": "invalid", "BREAKER_FAILURE_THRESHOLD": "0", "REDIS_TIMEOUT_MS": "-10"} {
		t.Run(k, func(t *testing.T) {
			if _, err := LoadConfig(env(map[string]string{k: v})); err == nil {
				t.Fatalf("accepted %s=%s", k, v)
			}
		})
	}
}
