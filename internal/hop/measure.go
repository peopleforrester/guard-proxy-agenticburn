// ABOUTME: Measures CountTokens latency from the hop's own process: the same client, signing and model
// ABOUTME: lookup a request goes through, called in a row, reported as the cold call and the warm ones.
// SPDX-License-Identifier: Apache-2.0
package hop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
)

// defaultQuestion is the Converse request measured when none is given.
const defaultQuestion = `{"messages":[{"role":"user","content":[{"text":"What is in a burrito?"}]}]}`

// Latency is what MeasureCount found.
type Latency struct {
	// BaseModel is the model the calls were counted as, and InputTokens what each one counted.
	BaseModel   string
	InputTokens int64
	// Cold is the first call, which opens the connection. Warm is every later call, shortest first.
	Cold time.Duration
	Warm []time.Duration
}

// Percentile is the warm latency that p percent of the warm calls were no slower than.
func (l Latency) Percentile(p int) time.Duration {
	rank := (len(l.Warm)*p + 99) / 100
	return l.Warm[max(rank, 1)-1]
}

// MeasureCount counts request, a Converse request body, as called calls times in a row, the way the hop
// counts a request before it calls the model, and writes each call's latency to progress as it returns.
// An empty request is a one-line question. The first failed call ends the measurement.
func MeasureCount(ctx context.Context, cfg Config, creds aws.CredentialsProvider, called string, request []byte, calls int, progress io.Writer) (Latency, error) {
	if calls < 2 {
		return Latency{}, errors.New("at least 2 calls are needed: one cold and one warm")
	}
	if len(request) == 0 {
		request = []byte(defaultQuestion)
	}
	req, err := parseRequest(request)
	if err != nil {
		return Latency{}, err
	}
	client := newBedrockClient(cfg.Bedrock, creds)
	lookupCtx, cancel := context.WithTimeout(ctx, cfg.Bedrock.CountTimeout.Duration)
	m, err := newResolver(cfg.Models, client.profileModels).resolve(lookupCtx, called)
	cancel()
	if err != nil {
		return Latency{}, err
	}
	out := Latency{BaseModel: m.id}
	for i := 1; i <= calls; i++ {
		callCtx, cancel := context.WithTimeout(ctx, cfg.Bedrock.CountTimeout.Duration)
		started := time.Now()
		out.InputTokens, err = client.countTokens(callCtx, m.id, req.countInput())
		took := time.Since(started)
		cancel()
		if err != nil {
			return Latency{}, fmt.Errorf("call %d of %d: %w", i, calls, err)
		}
		kind := "warm"
		if i == 1 {
			kind, out.Cold = "cold", took
		} else {
			out.Warm = append(out.Warm, took)
		}
		fmt.Fprintf(progress, "[%d/%d] %s %.1f ms\n", i, calls, kind, ms(took))
	}
	sort.Slice(out.Warm, func(a, b int) bool { return out.Warm[a] < out.Warm[b] })
	return out, nil
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// Summary is the measurement in one line, for the record.
func (l Latency) Summary(called string) string {
	return fmt.Sprintf("CountTokens for %s, counted as %s (%d input tokens): cold %.1f ms; %d warm calls p50 %.1f ms, p95 %.1f ms, max %.1f ms",
		called, l.BaseModel, l.InputTokens, ms(l.Cold), len(l.Warm), ms(l.Percentile(50)), ms(l.Percentile(95)), ms(l.Warm[len(l.Warm)-1]))
}
