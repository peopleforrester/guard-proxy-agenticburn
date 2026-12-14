// ABOUTME: Maps the model id a request names to the base model the hop counts and prices it as: a base
// ABOUTME: id, a foundation-model ARN, a geographic inference profile, or an application inference profile.
// SPDX-License-Identifier: Apache-2.0
package hop

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/peopleforrester/guard-proxy-agenticburn/internal/budget"
)

// model is a base model the hop has prices for.
type model struct {
	id        string
	prices    budget.Prices
	maxTokens int64
}

// errNoPrices refuses a model id that names no configured base model.
var errNoPrices = errors.New("the hop has no prices for this model")

// resolver maps a called model id to its base model. Bedrock's CountTokens takes base model ids only
// and refuses every inference profile, so a profile is counted as the model it routes to
// (Unleash_an_Agent_Watch_It_Burn#737, measured 2026-11-13).
type resolver struct {
	byID map[string]model
	// lookup reads the model ARNs an application inference profile routes to.
	lookup func(ctx context.Context, arn string) ([]string, error)

	mu       sync.Mutex
	profiles map[string]model
}

func newResolver(models []Model, lookup func(context.Context, string) ([]string, error)) *resolver {
	r := &resolver{byID: map[string]model{}, lookup: lookup, profiles: map[string]model{}}
	for _, m := range models {
		r.byID[m.ID] = model{id: m.ID, prices: m.prices, maxTokens: m.MaxTokens}
	}
	return r
}

// resolve is the base model called names. It returns errNoPrices, wrapped, for an id that names no
// configured model, and the lookup's own error when an application inference profile cannot be read.
func (r *resolver) resolve(ctx context.Context, called string) (model, error) {
	kind, id := called, called
	if strings.HasPrefix(called, "arn:") {
		// arn:partition:bedrock:region:account:kind/id, where a base model id may itself hold a ':'.
		parts := strings.SplitN(called, ":", 6)
		if len(parts) != 6 || parts[2] != "bedrock" {
			return model{}, fmt.Errorf("%w: %s", errNoPrices, called)
		}
		var found bool
		if kind, id, found = strings.Cut(parts[5], "/"); !found {
			return model{}, fmt.Errorf("%w: %s", errNoPrices, called)
		}
	} else {
		kind = "model-or-profile"
	}
	switch kind {
	case "foundation-model":
		return r.base(id, called)
	case "inference-profile", "model-or-profile":
		if m, ok := r.byID[id]; ok {
			return m, nil
		}
		// A geographic profile is its base model's id behind one label: us., eu., apac., global.
		if _, rest, found := strings.Cut(id, "."); found {
			if m, ok := r.byID[rest]; ok {
				return m, nil
			}
		}
		return model{}, fmt.Errorf("%w: %s", errNoPrices, called)
	case "application-inference-profile":
		return r.application(ctx, called)
	}
	return model{}, fmt.Errorf("%w: %s", errNoPrices, called)
}

func (r *resolver) base(id, called string) (model, error) {
	if m, ok := r.byID[id]; ok {
		return m, nil
	}
	return model{}, fmt.Errorf("%w: %s", errNoPrices, called)
}

// application reads an application inference profile once and remembers its base model: a profile's
// model cannot change after it is made. A failed read is not remembered.
func (r *resolver) application(ctx context.Context, arn string) (model, error) {
	r.mu.Lock()
	m, known := r.profiles[arn]
	r.mu.Unlock()
	if known {
		return m, nil
	}
	arns, err := r.lookup(ctx, arn)
	if err != nil {
		return model{}, fmt.Errorf("reading inference profile %s: %w", arn, err)
	}
	if len(arns) == 0 {
		return model{}, fmt.Errorf("%w: inference profile %s routes to no model", errNoPrices, arn)
	}
	// A profile copied from a geographic one lists the same model once per region.
	base := ""
	for _, a := range arns {
		parts := strings.SplitN(a, ":", 6)
		kind, id, _ := strings.Cut(parts[len(parts)-1], "/")
		if len(parts) != 6 || kind != "foundation-model" || id == "" {
			return model{}, fmt.Errorf("%w: inference profile %s routes to %s", errNoPrices, arn, a)
		}
		if base != "" && id != base {
			return model{}, fmt.Errorf("%w: inference profile %s routes to more than one model (%s and %s)", errNoPrices, arn, base, id)
		}
		base = id
	}
	m, err = r.base(base, arn+" ("+base+")")
	if err != nil {
		return model{}, err
	}
	r.mu.Lock()
	r.profiles[arn] = m
	r.mu.Unlock()
	return m, nil
}
