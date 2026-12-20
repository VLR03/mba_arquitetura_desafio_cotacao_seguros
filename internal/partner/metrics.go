package partner

import (
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

type partnerMetrics struct {
	state       metric.Int64Gauge
	transitions metric.Int64Counter
	duration    metric.Float64Histogram
}

func newPartnerMetrics() *partnerMetrics {
	meter := otel.Meter("prumo/partner")
	// Static names/descriptions, no dynamic user input. The SDK returns
	// usable no-op instruments even when telemetry is disabled.
	state, _ := meter.Int64Gauge("quotation_breaker_state", metric.WithDescription("Closed=0, open=1, half-open=2"))
	transitions, _ := meter.Int64Counter("quotation_breaker_transitions", metric.WithDescription("Breaker state changes by partner, from and to"))
	duration, _ := meter.Float64Histogram("quotation_partner_duration", metric.WithUnit("s"), metric.WithDescription("Duration of actual partner calls, including failures"),
		metric.WithExplicitBucketBoundaries(0.025, 0.05, 0.1, 0.15, 0.2, 0.3, 0.5, 0.8, 1, 1.3, 1.5, 1.7, 1.8, 2, 2.1, 3, 6))
	return &partnerMetrics{state, transitions, duration}
}
