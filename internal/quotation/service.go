package quotation

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

type Quoter interface {
	Quote(ctx context.Context, p platform.Partner, request any) (partner.Quote, error)
}

type Service struct {
	partners  []platform.Partner
	quoter    Quoter
	cache     QuoteCache
	ttl       time.Duration
	now       func() time.Time
	resilient bool
	lookups   metric.Int64Counter
}

// NewService retains the pre-existing composition contract for consumers and
// regression tests of the starter. The HTTP application's boot always chooses
// NewResilientService, including when Redis is unreachable.
func NewService(partners []platform.Partner, quoter Quoter) *Service {
	return &Service{partners: partners, quoter: quoter, now: time.Now}
}

func NewResilientService(partners []platform.Partner, quoter Quoter, cache QuoteCache, ttl time.Duration) *Service {
	lookups, _ := otel.Meter("prumo/quotation").Int64Counter("quotation_cache_lookups",
		metric.WithDescription("Cache lookups by partner and result (hit or miss)"))
	return &Service{partners: partners, quoter: quoter, cache: cache, ttl: ttl, now: time.Now, resilient: true, lookups: lookups}
}

func (s *Service) Quote(ctx context.Context, tenant string, request Request) (Response, error) {
	start := s.now()
	forPartner := partnerRequest{Broker: tenant, Request: request}
	quotes := make([]partner.Quote, 0, len(s.partners))
	missing := make([]MissingPartner, 0, len(s.partners))
	for _, p := range s.partners {
		var quote partner.Quote
		var err error
		if s.resilient {
			quote, err = s.resilientQuote(ctx, tenant, p, request, forPartner)
		} else {
			quote, err = s.quoter.Quote(ctx, p, forPartner)
		}
		if err != nil {
			if !s.resilient {
				return Response{}, err
			}
			reason := "unavailable"
			var failure *partner.Error
			if errors.As(err, &failure) && failure.Kind != "" {
				reason = failure.Kind
			}
			missing = append(missing, MissingPartner{Partner: p.Name, Reason: reason})
			continue
		}
		quotes = append(quotes, quote)
	}
	if s.resilient {
		// A later partner can consume time after an earlier quote was fetched.
		// Recompute age and remaining validity at presentation; never display
		// an expired origin merely because it was valid at lookup time.
		now := s.now()
		valid := quotes[:0]
		for _, q := range quotes {
			if q.ExpiresAt.Sub(now) < time.Second {
				missing = append(missing, MissingPartner{Partner: q.Partner, Reason: "unavailable"})
				continue
			}
			q.ValidForSeconds = int64(q.ExpiresAt.Sub(now) / time.Second)
			q.AgeSeconds = int64(now.Sub(*q.ObtainedAt) / time.Second)
			valid = append(valid, q)
		}
		quotes = valid
	}
	sort.Slice(quotes, func(i, j int) bool { return quotes[i].PremiumCents < quotes[j].PremiumCents })
	response := Response{TenantID: tenant, Quotes: quotes, ElapsedMs: s.now().Sub(start).Milliseconds(),
		Degraded: len(missing) > 0, MissingPartners: missing}
	if s.resilient && len(quotes) == 0 {
		return response, &NoQuotesError{Missing: missing}
	}
	return response, nil
}

func (s *Service) lookup(ctx context.Context, p, result string) {
	s.lookups.Add(ctx, 1, metric.WithAttributes(attribute.String("partner", p), attribute.String("result", result)))
}

func (s *Service) resilientQuote(ctx context.Context, tenant string, p platform.Partner, request Request, forPartner partnerRequest) (partner.Quote, error) {
	key := cacheKey(tenant, p.Name, request)
	if s.cache != nil {
		entry, found, err := s.cache.Get(ctx, key)
		now := s.now()
		if err == nil && found && entry.usable(now, p.Name) {
			q := entry.presented(now, "cache")
			s.lookup(ctx, p.Name, "hit")
			trace.SpanFromContext(ctx).AddEvent("cache.hit", trace.WithAttributes(
				attribute.String("partner", p.Name), attribute.Int64("age_seconds", q.AgeSeconds)))
			return q, nil
		}
		if err != nil {
			trace.SpanFromContext(ctx).AddEvent("cache.unavailable", trace.WithAttributes(attribute.String("partner", p.Name)))
		}
	}
	s.lookup(ctx, p.Name, "miss")
	started := s.now()
	q, err := s.quoter.Quote(ctx, p, forPartner)
	if err != nil {
		return partner.Quote{}, err
	}
	// Validity is bounded conservatively from call start, not extended by
	// network latency, later cache hits or the commercial 24h ceiling.
	quoteTTL := time.Duration(min(q.ValidForSeconds, int64(86400))) * time.Second
	ttl := min(s.ttl, quoteTTL, 24*time.Hour)
	entry := CacheEntry{Quote: q, ObtainedAt: started, ExpiresAt: started.Add(ttl)}
	now := s.now()
	if !entry.usable(now, p.Name) {
		return partner.Quote{}, &partner.Error{Partner: p.Name, Reason: "quote has no usable validity or origin", Kind: "unavailable"}
	}
	if s.cache != nil {
		if err := s.cache.Set(ctx, key, entry, entry.ExpiresAt.Sub(now)); err != nil {
			trace.SpanFromContext(ctx).AddEvent("cache.unavailable", trace.WithAttributes(attribute.String("partner", p.Name)))
		}
	}
	return entry.presented(s.now(), "partner"), nil
}

type NoQuotesError struct{ Missing []MissingPartner }

func (*NoQuotesError) Error() string { return "no partner quote available" }
