// ABOUTME: The budget hop's configuration: one YAML file decoded strictly, then validated. It names the
// ABOUTME: cap, the ledger's file, the Bedrock region and every model the hop may call with its prices.
// SPDX-License-Identifier: Apache-2.0
package hop

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/peopleforrester/guard-proxy-agenticburn/internal/budget"
	"github.com/peopleforrester/guard-proxy-agenticburn/internal/config"
)

// Config is the whole of the hop's configuration. There are no defaults for what bounds spend: the cap,
// the ledger's file and each model's prices and output ceiling must be written.
type Config struct {
	// Listen is the address the HTTP server binds, as host:port.
	Listen string `yaml:"listen"`
	// StorePath is the bbolt file the ledger keeps spend and open reservations in. It belongs on a
	// volume that outlives the container, and to this process alone.
	StorePath string `yaml:"store_path"`
	// CapUSD is the most the models behind the hop may cost, counted from the ledger's first start.
	CapUSD  float64 `yaml:"cap_usd"`
	Bedrock Bedrock `yaml:"bedrock"`
	// Models is every base model the hop may call. A request for any other model is refused.
	Models []Model `yaml:"models"`
}

// Bedrock is where the hop counts and calls.
type Bedrock struct {
	// Region signs every call and names the default endpoints.
	Region string `yaml:"region"`
	// Endpoint is the Bedrock runtime endpoint, https://bedrock-runtime.<region>.amazonaws.com when unset.
	Endpoint string `yaml:"endpoint"`
	// ControlEndpoint is the Bedrock control plane, which an application inference profile is read
	// from, https://bedrock.<region>.amazonaws.com when unset.
	ControlEndpoint string `yaml:"control_endpoint"`
	// CountTimeout bounds one CountTokens call and one inference profile lookup. Past it the request is
	// refused.
	CountTimeout config.Duration `yaml:"count_timeout"`
	// Timeout bounds one model call, from sending it to the end of its reply or stream.
	Timeout config.Duration `yaml:"timeout"`
}

// Model is one base model, by the id CountTokens takes.
type Model struct {
	// ID is the base model id, such as anthropic.claude-haiku-4-5-20251001-v1:0. Inference profiles of
	// the model are matched to it.
	ID string `yaml:"id"`
	// USDPer1KIn and USDPer1KOut are the model's list prices per 1,000 input and output tokens.
	USDPer1KIn  float64 `yaml:"usd_per_1k_in"`
	USDPer1KOut float64 `yaml:"usd_per_1k_out"`
	// MaxTokens is the most output one call may ask for. A request with no maxTokens gets it, and a
	// request asking for more is lowered to it.
	MaxTokens int64 `yaml:"max_tokens"`

	prices budget.Prices
}

// DefaultCountTimeout is count_timeout when the file sets none. Warm CountTokens calls measured about
// 125 ms and cold ones up to 580 ms (Unleash_an_Agent_Watch_It_Burn#737, 2026-11-13).
const DefaultCountTimeout = 2 * time.Second

// DefaultTimeout is timeout when the file sets none.
const DefaultTimeout = 5 * time.Minute

// LoadConfig reads and validates the configuration at path.
func LoadConfig(path string) (Config, error) {
	c := Config{Bedrock: Bedrock{
		CountTimeout: config.Duration{Duration: DefaultCountTimeout},
		Timeout:      config.Duration{Duration: DefaultTimeout},
	}}
	if strings.TrimSpace(path) == "" {
		return Config{}, errors.New("config: --config is required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	// An unknown key is most often a misspelled one, and ignoring it would leave a default in its place.
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("config: %s: %w", path, err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("config: %s: more than one YAML document", path)
	}
	if err := c.validate(); err != nil {
		return Config{}, fmt.Errorf("config: %s: %w", path, err)
	}
	return c, nil
}

func (c *Config) validate() error {
	c.Listen, c.StorePath = strings.TrimSpace(c.Listen), strings.TrimSpace(c.StorePath)
	b := &c.Bedrock
	b.Region = strings.TrimSpace(b.Region)
	if c.Listen == "" {
		return errors.New("listen is required")
	}
	if c.StorePath == "" {
		return errors.New("store_path is required: spend is never kept in memory alone")
	}
	if _, err := budget.FromUSD(c.CapUSD); err != nil {
		return fmt.Errorf("cap_usd: %w", err)
	}
	if b.Region == "" {
		return errors.New("bedrock.region is required")
	}
	var err error
	if b.Endpoint, err = endpoint(b.Endpoint, "https://bedrock-runtime."+b.Region+".amazonaws.com"); err != nil {
		return fmt.Errorf("bedrock.endpoint: %w", err)
	}
	if b.ControlEndpoint, err = endpoint(b.ControlEndpoint, "https://bedrock."+b.Region+".amazonaws.com"); err != nil {
		return fmt.Errorf("bedrock.control_endpoint: %w", err)
	}
	if b.CountTimeout.Duration <= 0 || b.Timeout.Duration <= 0 {
		return errors.New("bedrock.count_timeout and bedrock.timeout must be above 0")
	}
	if len(c.Models) == 0 {
		return errors.New("models is required: the hop calls only models it has prices for")
	}
	seen := map[string]bool{}
	for i := range c.Models {
		m := &c.Models[i]
		m.ID = strings.TrimSpace(m.ID)
		if m.ID == "" || strings.ContainsAny(m.ID, "/ ") || strings.HasPrefix(m.ID, "arn:") {
			return fmt.Errorf("models[%d].id %q is not a base model id", i, m.ID)
		}
		if seen[m.ID] {
			return fmt.Errorf("models[%d].id %q is listed twice", i, m.ID)
		}
		seen[m.ID] = true
		if m.prices, err = budget.PricesPer1K(m.USDPer1KIn, m.USDPer1KOut); err != nil {
			return fmt.Errorf("models[%d] (%s): %w", i, m.ID, err)
		}
		if m.MaxTokens < 1 {
			return fmt.Errorf("models[%d] (%s): max_tokens must be above 0", i, m.ID)
		}
	}
	return nil
}

// endpoint is value without a trailing slash, or fallback when value is blank. It must be an http or
// https URL with a host and nothing after it.
func endpoint(value, fallback string) (string, error) {
	value = strings.TrimRight(strings.TrimSpace(value), "/")
	if value == "" {
		return fallback, nil
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" || u.RawQuery != "" {
		return "", fmt.Errorf("%q is not an http or https URL of a host", value)
	}
	return value, nil
}
