package quotation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

type memoryQuoteCache struct {
	values map[string]CacheEntry
	fail   bool
	writes int
}

func (c *memoryQuoteCache) Get(_ context.Context, key string) (CacheEntry, bool, error) {
	if c.fail {
		return CacheEntry{}, false, errors.New("redis down")
	}
	e, ok := c.values[key]
	return e, ok, nil
}
func (c *memoryQuoteCache) Set(_ context.Context, key string, e CacheEntry, _ time.Duration) error {
	if c.fail {
		return errors.New("redis down")
	}
	c.values[key] = e
	c.writes++
	return nil
}

type resilientQuoter struct {
	calls map[string]int
	fail  map[string]bool
	ttl   int64
}

func (q *resilientQuoter) Quote(_ context.Context, p platform.Partner, r any) (partner.Quote, error) {
	q.calls[p.Name]++
	if q.fail[p.Name] {
		return partner.Quote{}, &partner.Error{Partner: p.Name, Kind: "circuit_open", Reason: "open"}
	}
	return partner.Quote{Partner: p.Name, QuoteID: r.(partnerRequest).Broker + "-origin-" + p.Name,
		PremiumCents: defaultPremiums()[p.Name], Currency: "BRL", CoverageCents: 5000000,
		ValidForSeconds: q.ttl}, nil
}
func resilientFixture() (*Service, *resilientQuoter, *memoryQuoteCache, *time.Time) {
	c := &memoryQuoteCache{values: make(map[string]CacheEntry)}
	q := &resilientQuoter{calls: make(map[string]int), fail: make(map[string]bool), ttl: 300}
	s := NewResilientService(threePartners, q, c, 300*time.Second)
	now := time.Unix(1000, 0)
	s.now = func() time.Time { return now }
	return s, q, c, &now
}

func TestResilientCacheIsolationAndOrigin(t *testing.T) {
	s, q, c, now := resilientFixture()
	req := validRequest()
	ctx := context.Background()
	first, err := s.Quote(ctx, "corretora-a", req)
	if err != nil || first.Degraded || c.writes != 3 {
		t.Fatalf("first: %+v, %v", first, err)
	}
	*now = now.Add(30 * time.Second)
	q.fail["partner-flaky"] = true // valid cache must precede the breaker
	cached, err := s.Quote(ctx, "corretora-a", req)
	if err != nil || cached.Degraded {
		t.Fatalf("cache: %+v, %v", cached, err)
	}
	for i, quote := range cached.Quotes {
		if quote.Source != "cache" || quote.AgeSeconds != 30 || quote.ValidForSeconds != 270 || quote.QuoteID != first.Quotes[i].QuoteID || quote.PremiumCents != first.Quotes[i].PremiumCents {
			t.Fatalf("bad provenance: %+v", quote)
		}
		if q.calls[quote.Partner] != 1 {
			t.Fatal("hit consulted partner")
		}
	}
	other, err := s.Quote(ctx, "corretora-b", req)
	if err != nil || !other.Degraded || len(other.Quotes) != 2 || len(other.MissingPartners) != 1 {
		t.Fatalf("other tenant: %+v %v", other, err)
	}
	for _, quote := range other.Quotes {
		if quote.Source != "partner" || !strings.HasPrefix(quote.QuoteID, "corretora-b-origin-") {
			t.Fatalf("tenant cache leaked: %+v", quote)
		}
	}
	changed := req
	changed.Vehicle.ValueCents++
	if cacheKey("corretora-a", "partner-slow", req) == cacheKey("corretora-a", "partner-slow", changed) {
		t.Fatal("risk change reused key")
	}
	if cacheKey("a:b", "c", req) == cacheKey("a", "b:c", req) {
		t.Fatal("ambiguous key")
	}
	if cacheKey("a", "p", req) == cacheKey("b", "p", req) {
		t.Fatal("tenant absent")
	}
	*now = now.Add(270 * time.Second)
	expired, err := s.Quote(ctx, "corretora-a", req)
	if err != nil || !expired.Degraded || len(expired.Quotes) != 2 {
		t.Fatalf("expired cache was used: %+v %v", expired, err)
	}
}

func TestResilientTTLBoundAndCacheFailure(t *testing.T) {
	s, q, c, now := resilientFixture()
	q.ttl = 20
	req := validRequest()
	if _, err := s.Quote(context.Background(), "corretora-a", req); err != nil {
		t.Fatal(err)
	}
	for _, e := range c.values {
		if e.ExpiresAt.Sub(e.ObtainedAt) != 20*time.Second {
			t.Fatal("ignored upstream validity")
		}
	}
	*now = now.Add(20 * time.Second)
	c.fail = true
	q.fail["partner-degrading"] = true
	response, err := s.Quote(context.Background(), "corretora-a", req)
	if err != nil || !response.Degraded || len(response.Quotes) != 2 || q.calls["partner-slow"] != 2 {
		t.Fatalf("cache failure: %+v %v", response, err)
	}
	if response.Quotes[0].PremiumCents > response.Quotes[1].PremiumCents {
		t.Fatal("not sorted")
	}
}

func TestResilientHTTPPartialAndExplicitRefusal(t *testing.T) {
	s, q, c, _ := resilientFixture()
	c.fail = true
	q.fail["partner-flaky"] = true
	h := NewAPI(s, []string{"corretora-a"}).Routes()
	response := postQuotes(h, "corretora-a", validBody)
	var body Response
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !body.Degraded || len(body.Quotes) != 2 || body.MissingPartners[0].Reason != "circuit_open" || response.Header().Get(TenantHeader) != "corretora-a" {
		t.Fatalf("partial: %d %s", response.Code, response.Body)
	}
	q.fail["partner-slow"] = true
	q.fail["partner-degrading"] = true
	response = postQuotes(h, "corretora-a", validBody)
	var refusal struct {
		Error    string           `json:"error"`
		Degraded bool             `json:"degraded"`
		Missing  []MissingPartner `json:"missing_partners"`
		Action   string           `json:"action"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &refusal); err != nil {
		t.Fatal(err)
	}
	if response.Code != 502 || refusal.Error != "no partner quote available" || !refusal.Degraded || len(refusal.Missing) != 3 || refusal.Action == "" {
		t.Fatalf("refusal: %d %s", response.Code, response.Body)
	}
}
