package partner

import (
	"context"
	"sync"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type State int64

const (
	Closed State = iota
	Open
	HalfOpen
)

func (s State) String() string {
	switch s {
	case Closed:
		return "closed"
	case Open:
		return "open"
	case HalfOpen:
		return "half_open"
	default:
		return "unknown"
	}
}

type outcome uint8

const (
	neutral outcome = iota
	succeeded
	failed
)

type permit struct{ generation uint64 }

// breaker is local to one partner and process. Its lock protects only state,
// never network I/O. Each transition invalidates permissions from older epochs.
type breaker struct {
	mu         sync.Mutex
	name       string
	state      State
	generation uint64
	failures   []time.Time
	openedAt   time.Time
	policy     platform.Resilience
	now        func() time.Time
	metrics    *partnerMetrics
}

func newBreaker(name string, policy platform.Resilience, now func() time.Time, metrics *partnerMetrics) *breaker {
	b := &breaker{name: name, policy: policy, now: now, metrics: metrics}
	b.recordState()
	return b
}

func (b *breaker) recordState() {
	b.metrics.state.Record(context.Background(), int64(b.state), metric.WithAttributes(attribute.String("partner", b.name)))
}

func (b *breaker) transition(to State, at time.Time) {
	from := b.state
	b.state = to
	b.generation++
	b.failures = nil
	if to == Open {
		b.openedAt = at
	}
	b.recordState()
	b.metrics.transitions.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("partner", b.name), attribute.String("from", from.String()), attribute.String("to", to.String())))
}

func (b *breaker) allow() (permit, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	switch b.state {
	case Open:
		if now.Sub(b.openedAt) < b.policy.OpenDuration {
			return permit{}, false
		}
		b.transition(HalfOpen, now)
		return permit{b.generation}, true
	case HalfOpen:
		return permit{}, false // one probe already in progress
	default:
		return permit{b.generation}, true
	}
}

func (b *breaker) finish(p permit, result outcome) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p.generation != b.generation {
		return
	}
	now := b.now()
	switch b.state {
	case HalfOpen:
		if result == succeeded {
			b.transition(Closed, now)
		} else {
			b.transition(Open, now)
		}
	case Closed:
		if result != failed {
			return
		}
		cutoff := now.Add(-b.policy.FailureWindow)
		keep := b.failures[:0]
		for _, t := range b.failures {
			if t.After(cutoff) {
				keep = append(keep, t)
			}
		}
		b.failures = append(keep, now)
		if len(b.failures) >= b.policy.FailureThreshold {
			b.transition(Open, now)
		}
	}
}
