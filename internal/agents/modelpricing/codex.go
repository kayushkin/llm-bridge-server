// Package modelpricing estimates session cost from the model catalog.
package modelpricing

import "github.com/kayushkin/llm-bridge/msg"

// CacheReadShareOfInputPrice is the evaluation reports' estimate. The
// catalog lists only ordinary input and output rates per million tokens.
const CacheReadShareOfInputPrice = 0.10

// codexServiceTierPriceMultiples is what a call at each service tier costs
// against the catalog's price, which is standard speed's. OpenAI lists the
// priority tier, Codex's Fast, at twice standard for every model
// (developers.openai.com/api/docs/pricing, 2026-12-28).
var codexServiceTierPriceMultiples = map[string]float64{"": 1, "priority": 2}

// CodexCallUSD counts each token once. The wrapper excludes cache reads
// from input and includes reasoning in output. known is false for a service
// tier with no price here.
func CodexCallUSD(call *msg.APICallEvent, inputPerMillion, outputPerMillion float64) (usd float64, known bool) {
	multiple, known := codexServiceTierPriceMultiples[call.ServiceTier]
	input := float64(call.InputTokens) + CacheReadShareOfInputPrice*float64(call.CacheReadTokens)
	return multiple * (input*inputPerMillion + float64(call.OutputTokens)*outputPerMillion) / 1e6, known
}
