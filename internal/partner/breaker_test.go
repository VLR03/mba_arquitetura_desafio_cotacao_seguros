package partner

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

const successfulQuote = `{"quote_id":"original","premium_cents":123456,"currency":"BRL","coverage_cents":5000000,"valid_for_seconds":300}`

func TestBreakerPreventsHTTPAndRecovers(t *testing.T) {
	var calls atomic.Int64
	var healthy atomic.Bool
	p, closeServer := testPartner(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !healthy.Load() {
			w.WriteHeader(503)
			return
		}
		_, _ = w.Write([]byte(successfulQuote))
	}))
	defer closeServer()
	cfg := platform.DefaultResilience()
	c := NewProtectedClient(cfg, nil)
	now := time.Unix(100, 0)
	c.now = func() time.Time { return now }
	ctx := context.Background()
	quote := func() error { _, err := c.Quote(ctx, p, map[string]string{}); return err }
	for i := 0; i < cfg.FailureThreshold; i++ {
		if quote() == nil {
			t.Fatal("expected failure")
		}
	}
	b := c.breakerFor(p.Name)
	if b.state != Open {
		t.Fatalf("state=%v", b.state)
	}
	for i := 0; i < 10; i++ {
		var e *Error
		if err := quote(); !errors.As(err, &e) || e.Kind != "circuit_open" {
			t.Fatalf("expected short circuit, got %v", err)
		}
	}
	if got := calls.Load(); got != int64(cfg.FailureThreshold) {
		t.Fatalf("open called partner: %d", got)
	}
	// Another partner gets a separate circuit.
	other := p
	other.Name = "other"
	if _, err := c.Quote(ctx, other, map[string]string{}); err == nil {
		t.Fatal("expected real remote error")
	}
	if calls.Load() != int64(cfg.FailureThreshold)+1 {
		t.Fatal("other partner was blocked")
	}
	now = now.Add(cfg.OpenDuration)
	if quote() == nil || b.state != Open {
		t.Fatal("failed half-open probe must reopen")
	}
	now = now.Add(cfg.OpenDuration)
	healthy.Store(true)
	if err := quote(); err != nil || b.state != Closed {
		t.Fatalf("successful probe did not close: %v, %v", err, b.state)
	}
	if err := quote(); err != nil {
		t.Fatal(err)
	}
}

func TestBreakerWindowAndHalfOpenSinglePermit(t *testing.T) {
	cfg := platform.DefaultResilience()
	now := time.Unix(100, 0)
	b := newBreaker("p", cfg, func() time.Time { return now }, newPartnerMetrics())
	old, _ := b.allow()
	b.finish(old, failed)
	now = now.Add(cfg.FailureWindow)
	for i := 0; i < cfg.FailureThreshold-1; i++ {
		token, ok := b.allow()
		if !ok {
			t.Fatal("expired failure counted")
		}
		b.finish(token, failed)
	}
	if b.state != Closed {
		t.Fatal("window did not expire")
	}
	late, _ := b.allow()
	trigger, _ := b.allow()
	b.finish(trigger, failed)
	if b.state != Open {
		t.Fatal("not open")
	}
	b.finish(late, succeeded)
	if b.state != Open {
		t.Fatal("old successful response closed the breaker")
	}
	now = now.Add(cfg.OpenDuration)
	probe, ok := b.allow()
	if !ok || b.state != HalfOpen {
		t.Fatal("expected half open probe")
	}
	if _, ok := b.allow(); ok {
		t.Fatal("second probe allowed")
	}
	b.finish(probe, succeeded)
	if b.state != Closed {
		t.Fatal("expected closed")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTimeoutCountsAndCallerCancellationDoesNot(t *testing.T) {
	cfg := platform.DefaultResilience()
	p := platform.Partner{Name: "test", BaseURL: "http://test"}
	c := NewProtectedClient(cfg, []platform.Partner{p})
	if c.http.Timeout != 2*time.Second {
		t.Fatalf("timeout %s", c.http.Timeout)
	}
	// Deterministically simulate the transport's deadline result without sleeping.
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i := 0; i < cfg.FailureThreshold; i++ {
		_, _ = c.Quote(ctx, p, nil)
	}
	if c.breakerFor(p.Name).state != Closed {
		t.Fatal("caller cancellation opened circuit")
	}
	for i := 0; i < cfg.FailureThreshold; i++ {
		_, err := c.Quote(context.Background(), p, nil)
		var e *Error
		if !errors.As(err, &e) || e.Kind != "timeout" {
			t.Fatalf("timeout not classified: %v", err)
		}
	}
	if c.breakerFor(p.Name).state != Open {
		t.Fatal("timeout did not open circuit")
	}
}
