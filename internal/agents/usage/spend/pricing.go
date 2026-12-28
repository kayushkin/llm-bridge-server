package spend

// Pricing holds per-million-token rates for one model. Cache rates derive from
// input via well-known multipliers (1.25x for 5m TTL writes, 2x for 1h TTL
// writes, 0.1x for cache reads), so we only store the canonical input/output
// pair and compute the rest at apply-time.
type Pricing struct {
	InputUSDPerMTok  float64
	OutputUSDPerMTok float64
}

// CacheWrite5mPerMTok is the 5-minute-TTL prompt-cache write rate.
func (p Pricing) CacheWrite5mPerMTok() float64 { return p.InputUSDPerMTok * 1.25 }

// CacheWrite1hPerMTok is the 1-hour-TTL prompt-cache write rate.
func (p Pricing) CacheWrite1hPerMTok() float64 { return p.InputUSDPerMTok * 2.0 }

// CacheReadPerMTok is the prompt-cache read rate (90% discount on input).
func (p Pricing) CacheReadPerMTok() float64 { return p.InputUSDPerMTok * 0.10 }

// PriceOf answers one model's rates by the id Anthropic reports it under, or an
// error when nobody recorded them.
type PriceOf func(model string) (Pricing, error)
