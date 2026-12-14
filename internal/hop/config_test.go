// ABOUTME: Tests of the budget hop's configuration: what a valid file yields, and that anything that
// ABOUTME: would leave spend unbounded, or a key the hop does not know, stops the load with its reason.
// SPDX-License-Identifier: Apache-2.0
package hop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const validConfig = `
listen: 127.0.0.1:8081
store_path: /var/lib/budget-hop/budget.db
cap_usd: 5
bedrock:
  region: us-west-2
models:
  - id: anthropic.claude-haiku-4-5-20251001-v1:0
    usd_per_1k_in: 0.001
    usd_per_1k_out: 0.005
    max_tokens: 4096
`

func load(t *testing.T, yaml string) (Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hop.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return LoadConfig(path)
}

func TestAValidConfigGetsTheRegionsEndpointsAndTheDefaultTimeouts(t *testing.T) {
	c, err := load(t, validConfig)
	if err != nil {
		t.Fatal(err)
	}
	if c.Bedrock.Endpoint != "https://bedrock-runtime.us-west-2.amazonaws.com" ||
		c.Bedrock.ControlEndpoint != "https://bedrock.us-west-2.amazonaws.com" {
		t.Fatalf("endpoints %q and %q", c.Bedrock.Endpoint, c.Bedrock.ControlEndpoint)
	}
	if c.Bedrock.CountTimeout.Duration != 2*time.Second || c.Bedrock.Timeout.Duration != 5*time.Minute {
		t.Fatalf("timeouts %v and %v", c.Bedrock.CountTimeout, c.Bedrock.Timeout)
	}
	if m := c.Models[0]; m.prices.In != 1_000 || m.prices.Out != 5_000 || m.MaxTokens != 4096 {
		t.Fatalf("model %+v", m)
	}
}

func TestSetEndpointsAndTimeoutsAreKept(t *testing.T) {
	c, err := load(t, strings.Replace(validConfig, "region: us-west-2",
		"region: us-west-2\n  endpoint: http://127.0.0.1:9000/\n  control_endpoint: http://127.0.0.1:9001\n  count_timeout: 750ms\n  timeout: 90s", 1))
	if err != nil {
		t.Fatal(err)
	}
	b := c.Bedrock
	if b.Endpoint != "http://127.0.0.1:9000" || b.ControlEndpoint != "http://127.0.0.1:9001" ||
		b.CountTimeout.Duration != 750*time.Millisecond || b.Timeout.Duration != 90*time.Second {
		t.Fatalf("bedrock %+v", b)
	}
}

func TestAConfigThatWouldLeaveSpendUnboundedIsRefused(t *testing.T) {
	for name, tc := range map[string]struct{ old, new, want string }{
		"no listen":                 {"listen: 127.0.0.1:8081", "", "listen is required"},
		"no store":                  {"store_path: /var/lib/budget-hop/budget.db", "", "store_path is required"},
		"no cap":                    {"cap_usd: 5", "", "cap_usd"},
		"a cap of 0":                {"cap_usd: 5", "cap_usd: 0", "cap_usd"},
		"a negative cap":            {"cap_usd: 5", "cap_usd: -1", "cap_usd"},
		"no region":                 {"region: us-west-2", "count_timeout: 2s", "bedrock.region is required"},
		"an endpoint with a path":   {"region: us-west-2", "region: us-west-2\n  endpoint: https://example.com/model", "bedrock.endpoint"},
		"an endpoint with no host":  {"region: us-west-2", "region: us-west-2\n  control_endpoint: bedrock", "bedrock.control_endpoint"},
		"a count timeout of 0":      {"region: us-west-2", "region: us-west-2\n  count_timeout: 0s", "must be above 0"},
		"a timeout that is no time": {"region: us-west-2", "region: us-west-2\n  timeout: soon", "soon"},
		"no input price":            {"    usd_per_1k_in: 0.001\n", "", "input price"},
		"an output price of 0":      {"usd_per_1k_out: 0.005", "usd_per_1k_out: 0", "output price"},
		"no output ceiling":         {"    max_tokens: 4096\n", "", "max_tokens must be above 0"},
		"a profile id as a model": {"id: anthropic.claude-haiku-4-5-20251001-v1:0",
			"id: arn:aws:bedrock:us-west-2:111122223333:application-inference-profile/abc", "not a base model id"},
		"an unknown key":   {"cap_usd: 5", "cap_usd: 5\ncap: 9", "field cap not found"},
		"a misspelled key": {"max_tokens: 4096", "max_token: 4096", "field max_token not found"},
		"a model twice": {"    max_tokens: 4096\n", "    max_tokens: 4096\n  - id: anthropic.claude-haiku-4-5-20251001-v1:0\n" +
			"    usd_per_1k_in: 0.001\n    usd_per_1k_out: 0.005\n    max_tokens: 4096\n", "listed twice"},
		"a second document": {"cap_usd: 5", "cap_usd: 5\n---\ncap_usd: 500", "more than one YAML document"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(validConfig, tc.old) {
				t.Fatalf("the valid config has no %q to replace", tc.old)
			}
			_, err := load(t, strings.Replace(validConfig, tc.old, tc.new, 1))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want one naming %q", err, tc.want)
			}
		})
	}
}

func TestAConfigWithNoModelsOrNoFileIsRefused(t *testing.T) {
	if _, err := load(t, validConfig[:strings.Index(validConfig, "models:")]); err == nil || !strings.Contains(err.Error(), "models is required") {
		t.Fatalf("error %v", err)
	}
	if _, err := LoadConfig(filepath.Join(t.TempDir(), "absent.yaml")); err == nil {
		t.Fatal("a missing file was loaded")
	}
	if _, err := LoadConfig(" "); err == nil || !strings.Contains(err.Error(), "--config is required") {
		t.Fatalf("error %v", err)
	}
}
