package partner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

type Quote struct {
	Partner         string     `json:"partner"`
	QuoteID         string     `json:"quote_id"`
	PremiumCents    int64      `json:"premium_cents"`
	Currency        string     `json:"currency"`
	CoverageCents   int64      `json:"coverage_cents"`
	ValidForSeconds int64      `json:"valid_for_seconds"`
	Source          string     `json:"source,omitempty"`
	ObtainedAt      *time.Time `json:"obtained_at,omitempty"`
	ExpiresAt       time.Time  `json:"-"`
	AgeSeconds      int64      `json:"age_seconds"`
}

type Client struct {
	http     *http.Client
	mu       sync.Mutex
	breakers map[string]*breaker
	policy   platform.Resilience
	now      func() time.Time
	metrics  *partnerMetrics
}

func NewClient() *Client {
	return NewProtectedClient(platform.DefaultResilience(), nil)
}

func NewProtectedClient(policy platform.Resilience, partners []platform.Partner) *Client {
	c := &Client{
		http:     &http.Client{Transport: platform.InstrumentTransport(http.DefaultTransport), Timeout: policy.PartnerTimeout},
		breakers: make(map[string]*breaker), policy: policy, now: time.Now, metrics: newPartnerMetrics(),
	}
	for _, p := range partners {
		c.breakerFor(p.Name)
	}
	return c
}

func (c *Client) breakerFor(name string) *breaker {
	c.mu.Lock()
	defer c.mu.Unlock()
	if b := c.breakers[name]; b != nil {
		return b
	}
	b := newBreaker(name, c.policy, c.now, c.metrics)
	c.breakers[name] = b
	return b
}

const responseLimit = 1 << 20

func (c *Client) Quote(ctx context.Context, p platform.Partner, request any) (Quote, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return Quote{}, &Error{Partner: p.Name, Reason: fmt.Sprintf("invalid request: %v", err)}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.BaseURL+"/quotes", bytes.NewReader(body))
	if err != nil {
		return Quote{}, &Error{Partner: p.Name, Reason: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	if err := ctx.Err(); err != nil {
		return Quote{}, &Error{Partner: p.Name, Reason: err.Error(), Kind: "unavailable"}
	}

	circuit := c.breakerFor(p.Name)
	permission, allowed := circuit.allow()
	if !allowed {
		trace.SpanFromContext(ctx).AddEvent("breaker.short_circuit", trace.WithAttributes(attribute.String("partner", p.Name)))
		return Quote{}, &Error{Partner: p.Name, Kind: "circuit_open", Reason: "circuit does not permit a call"}
	}

	started := time.Now()
	result := failed
	defer func() {
		if ctx.Err() != nil {
			result = neutral
		}
		circuit.finish(permission, result)
		status := "error"
		if result == succeeded {
			status = "success"
		}
		c.metrics.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(
			attribute.String("partner", p.Name), attribute.String("outcome", status)))
	}()

	response, err := c.http.Do(req)
	if err != nil {
		return Quote{}, &Error{Partner: p.Name, Reason: err.Error(), Kind: failureKind(err)}
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, responseLimit))
		return Quote{}, &Error{
			Partner: p.Name,
			Status:  response.StatusCode,
			Reason:  fmt.Sprintf("partner replied %d", response.StatusCode),
		}
	}

	var quote Quote
	if err := json.NewDecoder(io.LimitReader(response.Body, responseLimit)).Decode(&quote); err != nil {
		return Quote{}, &Error{Partner: p.Name, Reason: fmt.Sprintf("unreadable response: %v", err), Kind: failureKind(err)}
	}

	quote.Partner = p.Name
	// Origin metadata is assigned by the service, never trusted from the remote.
	quote.Source, quote.ObtainedAt, quote.AgeSeconds = "", nil, 0
	result = succeeded
	return quote, nil
}

type Error struct {
	Partner string
	Status  int
	Kind    string
	Reason  string
}

func (e *Error) Error() string {
	return fmt.Sprintf("partner %s: %s", e.Partner, e.Reason)
}

func failureKind(err error) string {
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return "timeout"
	}
	return "unavailable"
}
