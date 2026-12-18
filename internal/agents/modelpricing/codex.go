// Package modelpricing estimates session cost from the model catalog.
package modelpricing

import "github.com/kayushkin/llm-bridge/msg"

// CacheReadShareOfInputPrice is the evaluation reports' estimate. The
// catalog lists only ordinary input and output rates per million tokens.
const CacheReadShareOfInputPrice = 0.10

// CodexCallUSD counts each token once. The wrapper excludes cache reads
// from input and includes reasoning in output.
func CodexCallUSD(call *msg.APICallEvent, inputPerMillion, outputPerMillion float64) float64 {
	input := float64(call.InputTokens) + CacheReadShareOfInputPrice*float64(call.CacheReadTokens)
	return (input*inputPerMillion + float64(call.OutputTokens)*outputPerMillion) / 1e6
}
