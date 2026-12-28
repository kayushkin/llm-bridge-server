package possessions_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/possessions"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestAModelCallIsTriedAgainOnlyWhenARateLimitRefusedIt(t *testing.T) {
	rateLimited := errors.New("every model failed: the turn failed: Reconnecting... 1/5 (exceeded retry limit, last status: 429 Too Many Requests)")
	broken := errors.New("every model failed: no such model")
	for name, test := range map[string]struct {
		failures []error
		calls    int
		want     error
	}{
		"answers at once":              {nil, 1, nil},
		"answers after two refusals":   {[]error{rateLimited, rateLimited}, 3, nil},
		"refused past the last wait":   {[]error{rateLimited, rateLimited, rateLimited, rateLimited}, 3, rateLimited},
		"another failure is not tried": {[]error{broken}, 1, broken},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			caller := possessions.OneShotModelCaller{
				RunRole: func(context.Context, msg.OneShotRequest) (msg.OneShotResponse, error) {
					calls++
					if calls <= len(test.failures) {
						return msg.OneShotResponse{}, test.failures[calls-1]
					}
					return msg.OneShotResponse{Model: "reader", Parsed: json.RawMessage(`{}`)}, nil
				},
				ListPrice:      func(string) (possessions.ModelPrice, error) { return possessions.ModelPrice{}, nil },
				RateLimitWaits: []time.Duration{time.Millisecond, time.Millisecond},
			}
			_, err := caller.Ask(t.Context(), "role", "", "", nil, nil, 1)
			if !errors.Is(err, test.want) || calls != test.calls {
				t.Fatalf("%d calls and %v, want %d and %v", calls, err, test.calls, test.want)
			}
		})
	}
}

func TestAWaitForARateLimitEndsWithItsRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	calls := 0
	caller := possessions.OneShotModelCaller{
		RunRole: func(context.Context, msg.OneShotRequest) (msg.OneShotResponse, error) {
			calls++
			cancel()
			return msg.OneShotResponse{}, errors.New("429 Too Many Requests")
		},
		RateLimitWaits: []time.Duration{time.Hour},
	}
	if _, err := caller.Ask(ctx, "role", "", "", nil, nil, 1); err == nil || calls != 1 {
		t.Fatalf("%d calls and %v, want one and its refusal", calls, err)
	}
}
