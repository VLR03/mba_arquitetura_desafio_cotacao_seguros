package quotation

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/redis/go-redis/v9"
)

type CacheEntry struct {
	Quote      partner.Quote `json:"quote"`
	ObtainedAt time.Time     `json:"obtained_at"`
	ExpiresAt  time.Time     `json:"expires_at"`
}

type QuoteCache interface {
	Get(context.Context, string) (CacheEntry, bool, error)
	Set(context.Context, string, CacheEntry, time.Duration) error
}

type RedisCache struct {
	client  *redis.Client
	timeout time.Duration
}

func NewRedisCache(cfg platform.Resilience) *RedisCache {
	return &RedisCache{
		client: redis.NewClient(&redis.Options{
			Addr: cfg.RedisAddr, MaxRetries: -1, DialerRetries: 1, DialTimeout: cfg.RedisTimeout,
			ReadTimeout: cfg.RedisTimeout, WriteTimeout: cfg.RedisTimeout,
			PoolTimeout: cfg.RedisTimeout, ContextTimeoutEnabled: true,
		}),
		timeout: cfg.RedisTimeout,
	}
}

func (c *RedisCache) Close() error { return c.client.Close() }

func (c *RedisCache) Get(ctx context.Context, key string) (CacheEntry, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	value, err := c.client.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return CacheEntry{}, false, nil
	}
	if err != nil {
		return CacheEntry{}, false, err
	}
	var entry CacheEntry
	if err := json.Unmarshal(value, &entry); err != nil {
		return CacheEntry{}, false, err
	}
	return entry, true, nil
}

func (c *RedisCache) Set(ctx context.Context, key string, entry CacheEntry, ttl time.Duration) error {
	if ttl <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	value, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	return c.client.Set(ctx, key, value, ttl).Err()
}

// Request is a struct of JSON-supported fields. The handler normalizes it
// before the service is invoked. All risk fields are included in the digest;
// tenant and partner are separately encoded so delimiters cannot collide.
func cacheKey(tenant, partnerName string, request Request) string {
	data, _ := json.Marshal(request)
	encoder := base64.RawURLEncoding
	return fmt.Sprintf("prumo:quote:v1:%s:%s:%x", encoder.EncodeToString([]byte(tenant)),
		encoder.EncodeToString([]byte(partnerName)), sha256.Sum256(data))
}

func (e CacheEntry) usable(now time.Time, p string) bool {
	return e.Quote.Partner == p && e.Quote.QuoteID != "" && !e.ObtainedAt.IsZero() &&
		!now.Before(e.ObtainedAt) && e.ExpiresAt.Sub(now) >= time.Second
}

func (e CacheEntry) presented(now time.Time, source string) partner.Quote {
	q := e.Quote
	q.Source = source
	q.ExpiresAt = e.ExpiresAt
	q.ObtainedAt = &e.ObtainedAt
	q.AgeSeconds = int64(now.Sub(e.ObtainedAt) / time.Second)
	q.ValidForSeconds = max(0, int64(e.ExpiresAt.Sub(now)/time.Second))
	return q
}
