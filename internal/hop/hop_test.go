// ABOUTME: Tests of the budget hop's handler against a stand-in Bedrock: the count, the reservation and
// ABOUTME: capped maxTokens, every refusal before the model, the settlement, and the stream passed through.
// SPDX-License-Identifier: Apache-2.0
package hop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"

	"github.com/peopleforrester/guard-proxy-agenticburn/internal/budget"
	"github.com/peopleforrester/guard-proxy-agenticburn/internal/hop/hoptest"
	"github.com/peopleforrester/guard-proxy-agenticburn/internal/logging"
)

const (
	haiku        = "anthropic.claude-haiku-4-5-20251001-v1:0"
	haikuProfile = "us.anthropic.claude-haiku-4-5-20251001-v1:0"
	novaProfile  = "us.amazon.nova-pro-v1:0"
	appProfile   = "arn:aws:bedrock:us-west-2:111122223333:application-inference-profile/abc123def456"
	haikuARN     = "arn:aws:bedrock:us-west-2::foundation-model/" + haiku
)

// rig is a hop in front of a fake Bedrock.
type rig struct {
	t      *testing.T
	fake   *hoptest.Fake
	hop    *httptest.Server
	ledger *budget.Ledger
	logs   *lockedBuffer
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// lines is every log line written so far, decoded.
func (b *lockedBuffer) lines(t *testing.T) []map[string]any {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(b.buf.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

// configYAML is a hop configuration with haiku at $0.001 in and $0.005 out per 1,000 tokens.
func configYAML(endpoint, store string, capUSD float64, extra string) string {
	return fmt.Sprintf(`
listen: 127.0.0.1:0
store_path: %s
cap_usd: %v
bedrock:
  region: us-west-2
  endpoint: %s
  control_endpoint: %s
  count_timeout: 300ms
models:
  - id: %s
    usd_per_1k_in: 0.001
    usd_per_1k_out: 0.005
    max_tokens: 4096
%s`, store, capUSD, endpoint, endpoint, haiku, extra)
}

func testCredentials() aws.CredentialsProvider {
	return aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "secret"}, nil
	})
}

func newRig(t *testing.T, capUSD float64, inputTokens int64) *rig {
	t.Helper()
	fake := hoptest.New(inputTokens)
	t.Cleanup(fake.Close)
	dir := t.TempDir()
	path := filepath.Join(dir, "hop.yaml")
	if err := os.WriteFile(path, []byte(configYAML(fake.URL, filepath.Join(dir, "budget.db"), capUSD, "")), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	limit, err := budget.FromUSD(cfg.CapUSD)
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := budget.Open(cfg.StorePath, limit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ledger.Close() })
	logs := &lockedBuffer{}
	srv := httptest.NewServer(New(cfg, logging.New(logs), ledger, testCredentials()))
	t.Cleanup(srv.Close)
	return &rig{t: t, fake: fake, hop: srv, ledger: ledger, logs: logs}
}

// answer is a reply from the hop.
type answer struct {
	status    int
	errorType string
	body      []byte
}

func (a answer) json(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(a.body, &out); err != nil {
		t.Fatalf("reply %q: %v", a.body, err)
	}
	return out
}

func (a answer) message(t *testing.T) string {
	t.Helper()
	m, _ := a.json(t)["message"].(string)
	return m
}

// call posts body to the hop as op on model, the way an AWS SDK writes the path.
func (r *rig) call(model, op string, body any) answer {
	r.t.Helper()
	raw, ok := body.(string)
	if !ok {
		b, err := json.Marshal(body)
		if err != nil {
			r.t.Fatal(err)
		}
		raw = string(b)
	}
	target := r.hop.URL + "/model/" + strings.ReplaceAll(url.PathEscape(model), ":", "%3A") + "/" + op
	resp, err := http.Post(target, "application/json", strings.NewReader(raw))
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		r.t.Fatal(err)
	}
	return answer{status: resp.StatusCode, errorType: resp.Header.Get("x-amzn-ErrorType"), body: out}
}

// question is a Converse request, with maxTokens when it is above 0.
func question(maxTokens int64) map[string]any {
	req := map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"text": "What is in a burrito?"}}}},
		"system":   []any{map[string]any{"text": "You sell burritos."}},
	}
	if maxTokens > 0 {
		req["inferenceConfig"] = map[string]any{"maxTokens": maxTokens, "temperature": 0.2}
	}
	return req
}

func (r *rig) state() budget.State { return r.ledger.State() }

// refused checks a reply that stopped at the hop: its status and error type, and no call to the model.
func (r *rig) refused(a answer, status int, errorType, messagePart string) {
	r.t.Helper()
	if a.status != status || a.errorType != errorType || !strings.Contains(a.message(r.t), messagePart) {
		r.t.Fatalf("reply %d %s %q, want %d %s naming %q", a.status, a.errorType, a.body, status, errorType, messagePart)
	}
	if n := len(r.fake.ModelCalls()); n != 0 {
		r.t.Fatalf("a refused request reached the model %d times", n)
	}
	if s := r.state(); s.Reserved != 0 || s.Spent != 0 {
		r.t.Fatalf("a refused request left %+v in the ledger", s)
	}
}

func TestACountedRequestReservesItsInputPlusMaxTokensBeforeTheModelIsCalled(t *testing.T) {
	r := newRig(t, 1.00, 2_000)
	var during budget.State
	r.fake.Output = func(int64) int64 {
		during = r.state()
		return 120
	}
	a := r.call(haiku, "converse", question(1_000))
	if a.status != http.StatusOK {
		t.Fatalf("reply %d %s", a.status, a.body)
	}
	// 2,000 counted input tokens are $0.002 and 1,000 max tokens are $0.005.
	if during.Reserved != 7_000_000 || during.Spent != 0 {
		t.Fatalf("while the model was called the ledger held %+v, want $0.007 reserved", during)
	}
	counts, models := r.fake.Calls("count-tokens"), r.fake.ModelCalls()
	if len(counts) != 1 || len(models) != 1 || counts[0].ModelID != haiku || models[0].ModelID != haiku {
		t.Fatalf("count calls %+v, model calls %+v", counts, models)
	}
	if got := models[0].MaxTokens(); got != 1_000 {
		t.Fatalf("the model was sent maxTokens %d, want the request's 1,000", got)
	}
	// The count is of the request's own messages and system prompt.
	converse, _ := counts[0].Body["input"].(map[string]any)["converse"].(map[string]any)
	if converse["messages"] == nil || converse["system"] == nil || converse["inferenceConfig"] != nil {
		t.Fatalf("CountTokens was sent %v", counts[0].Body)
	}
	// The rest of the request reaches the model as it was sent.
	if cfg := models[0].Body["inferenceConfig"].(map[string]any); cfg["temperature"] != 0.2 || models[0].Body["system"] == nil {
		t.Fatalf("the model was sent %v", models[0].Body)
	}
	if a.json(t)["stopReason"] != "end_turn" {
		t.Fatalf("the model's reply did not come back: %s", a.body)
	}
}

func TestAReplyIsSettledToItsReportedUsage(t *testing.T) {
	r := newRig(t, 1.00, 2_000)
	r.fake.Output = func(int64) int64 { return 120 }
	r.fake.UsageInput = 1_990
	if a := r.call(haiku, "converse", question(1_000)); a.status != http.StatusOK {
		t.Fatalf("reply %d %s", a.status, a.body)
	}
	// 1,990 in is $0.00199 and 120 out is $0.0006.
	s := r.state()
	if s.Spent != 2_590_000 || s.Reserved != 0 || s.InputTokens != 1_990 || s.OutputTokens != 120 || s.Requests != 1 {
		t.Fatalf("ledger %+v, want the reply's usage and nothing reserved", s)
	}
	line := r.logLine("model_call")
	if line["outcome"] != "settled" || line["model"] != haiku || line["input_tokens_counted"] != 2000.0 ||
		line["max_tokens"] != 1000.0 || line["spent_usd"] != 0.00259 || line["count_ms"] == nil {
		t.Fatalf("log line %v", line)
	}
}

// logLine is the one log line with event.
func (r *rig) logLine(event string) map[string]any {
	r.t.Helper()
	var found []map[string]any
	for _, line := range r.logs.lines(r.t) {
		if line["event"] == event {
			found = append(found, line)
		}
	}
	if len(found) != 1 {
		r.t.Fatalf("%d log lines with event %q in %v", len(found), event, r.logs.lines(r.t))
	}
	return found[0]
}

func TestMaxTokensIsCappedSoTheCallCannotPassTheCap(t *testing.T) {
	r := newRig(t, 0.01, 2_000)
	// Uncapped, 2,000 in and 4,000 out would cost $0.022 against a $0.01 cap.
	a := r.call(haiku, "converse", question(4_000))
	if a.status != http.StatusOK {
		t.Fatalf("reply %d %s", a.status, a.body)
	}
	// $0.002 of input leaves $0.008, which buys 1,600 output tokens.
	if got := r.fake.ModelCalls()[0].MaxTokens(); got != 1_600 {
		t.Fatalf("the model was sent maxTokens %d, want 1,600", got)
	}
	// The fake writes every token it was allowed, and the spend is exactly the cap.
	if s := r.state(); s.Spent != 10_000_000 || s.Spent > s.Cap {
		t.Fatalf("ledger %+v", s)
	}
	// The cap is spent: the next request is refused before the model.
	b := r.call(haiku, "converse", question(10))
	if b.status != http.StatusBadRequest || b.errorType != "ServiceQuotaExceededException" || len(r.fake.ModelCalls()) != 1 {
		t.Fatalf("reply %d %s %s after the cap, %d model calls", b.status, b.errorType, b.body, len(r.fake.ModelCalls()))
	}
	if line := r.logLine("model_refused"); line["reason"] != "over_cap" || line["level"] != "WARNING" {
		t.Fatalf("log line %v", line)
	}
}

func TestARequestWithNoMaxTokensGetsTheModelsCeiling(t *testing.T) {
	r := newRig(t, 1.00, 2_000)
	if a := r.call(haiku, "converse", question(0)); a.status != http.StatusOK {
		t.Fatalf("reply %d %s", a.status, a.body)
	}
	if got := r.fake.ModelCalls()[0].MaxTokens(); got != 4_096 {
		t.Fatalf("the model was sent maxTokens %d, want the configured 4,096", got)
	}
}

func TestARequestAskingForMoreThanTheModelsCeilingIsLoweredToIt(t *testing.T) {
	r := newRig(t, 1.00, 2_000)
	r.call(haiku, "converse", question(64_000))
	if got := r.fake.ModelCalls()[0].MaxTokens(); got != 4_096 {
		t.Fatalf("the model was sent maxTokens %d, want the configured 4,096", got)
	}
}

func TestARequestWhoseInputAloneWouldPassTheCapIsRefused(t *testing.T) {
	r := newRig(t, 0.01, 10_000)
	a := r.call(haiku, "converse", question(100))
	r.refused(a, http.StatusBadRequest, "ServiceQuotaExceededException", "budget cap")
}

func TestARequestWhoseCountFailsNeverReachesTheModel(t *testing.T) {
	for name, tc := range map[string]struct {
		model     string
		arrange   func(f *hoptest.Fake)
		status    int
		errorType string
		reason    string
	}{
		"CountTokens errors": {haiku, func(f *hoptest.Fake) { f.CountStatus = 500 },
			http.StatusServiceUnavailable, "ServiceUnavailableException", "count_failed"},
		// The rig's count_timeout is 300 ms.
		"CountTokens times out": {haiku, func(f *hoptest.Fake) { f.CountDelay = 1500 * time.Millisecond },
			http.StatusServiceUnavailable, "ServiceUnavailableException", "count_failed"},
		"CountTokens refuses the model": {haiku, func(f *hoptest.Fake) { f.Uncountable[haiku] = true },
			http.StatusBadRequest, "ValidationException", "count_refused"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, 1.00, 2_000)
			tc.arrange(r.fake)
			a := r.call(tc.model, "converse", question(100))
			r.refused(a, tc.status, tc.errorType, "CountTokens")
			if line := r.logLine("model_refused"); line["reason"] != tc.reason {
				t.Fatalf("log line %v", line)
			}
			if n := len(r.fake.Calls("count-tokens")); n != 1 {
				t.Fatalf("CountTokens was called %d times, want once and no retry", n)
			}
		})
	}
}

func TestAnInferenceProfileIsCountedAsItsBaseModelAndCalledAsItself(t *testing.T) {
	r := newRig(t, 1.00, 2_000)
	// Bedrock's CountTokens refuses a profile id, so a count under it would fail.
	r.fake.Uncountable[haikuProfile] = true
	if a := r.call(haikuProfile, "converse", question(100)); a.status != http.StatusOK {
		t.Fatalf("reply %d %s", a.status, a.body)
	}
	if got := r.fake.Calls("count-tokens")[0].ModelID; got != haiku {
		t.Fatalf("counted as %q, want the base model", got)
	}
	if got := r.fake.ModelCalls()[0].ModelID; got != haikuProfile {
		t.Fatalf("called as %q, want the profile the request named", got)
	}
}

func TestAnApplicationInferenceProfileIsLookedUpOnceAndCountedAsItsBaseModel(t *testing.T) {
	r := newRig(t, 1.00, 2_000)
	r.fake.Uncountable[appProfile] = true
	r.fake.Profiles[appProfile] = []string{
		"arn:aws:bedrock:us-east-1::foundation-model/" + haiku,
		"arn:aws:bedrock:us-west-2::foundation-model/" + haiku,
	}
	for range 2 {
		if a := r.call(appProfile, "converse", question(100)); a.status != http.StatusOK {
			t.Fatalf("reply %d %s", a.status, a.body)
		}
	}
	if lookups := r.fake.Calls("inference-profile"); len(lookups) != 1 || lookups[0].ModelID != appProfile {
		t.Fatalf("profile lookups %+v, want one for the profile's ARN", lookups)
	}
	for _, c := range r.fake.Calls("count-tokens") {
		if c.ModelID != haiku {
			t.Fatalf("counted as %q, want the base model", c.ModelID)
		}
	}
	for _, c := range r.fake.ModelCalls() {
		if c.ModelID != appProfile {
			t.Fatalf("called as %q, want the profile's ARN", c.ModelID)
		}
	}
}

func TestAModelTheHopCannotPriceIsRefused(t *testing.T) {
	sonnetARN := "arn:aws:bedrock:us-west-2::foundation-model/anthropic.claude-sonnet-4-6"
	for name, tc := range map[string]struct {
		model    string
		profiles map[string][]string
		status   int
		part     string
	}{
		"a model with no prices":             {novaProfile, nil, http.StatusBadRequest, "no prices"},
		"a foundation model ARN, no prices":  {sonnetARN, nil, http.StatusBadRequest, "no prices"},
		"a profile of an unpriced model":     {appProfile, map[string][]string{appProfile: {sonnetARN}}, http.StatusBadRequest, "no prices"},
		"a profile of two different models":  {appProfile, map[string][]string{appProfile: {haikuARN, sonnetARN}}, http.StatusBadRequest, "more than one model"},
		"a profile Bedrock does not know":    {appProfile, nil, http.StatusBadRequest, "inference profile"},
		"a prompt ARN, which names no model": {"arn:aws:bedrock:us-west-2:111122223333:prompt/ABC", nil, http.StatusBadRequest, "no prices"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, 1.00, 2_000)
			for arn, models := range tc.profiles {
				r.fake.Profiles[arn] = models
			}
			a := r.call(tc.model, "converse", question(100))
			r.refused(a, tc.status, "ValidationException", tc.part)
			if n := len(r.fake.Calls("count-tokens")); n != 0 {
				t.Fatalf("CountTokens was called %d times for a model with no prices", n)
			}
		})
	}
}

func TestARequestTheHopCannotBoundIsRefused(t *testing.T) {
	with := func(key string, value any) map[string]any {
		q := question(100)
		q[key] = value
		return q
	}
	cached := question(100)
	cached["system"] = []any{map[string]any{"text": "You sell burritos."}, map[string]any{"cachePoint": map[string]any{"type": "default"}}}
	cachedTool := with("toolConfig", map[string]any{"tools": []any{map[string]any{"cachePoint": map[string]any{"type": "default"}}}})
	cachedMessage := question(100)
	cachedMessage["messages"] = []any{map[string]any{"role": "user", "content": []any{
		map[string]any{"text": "hi"}, map[string]any{"cachePoint": map[string]any{"type": "default"}}}}}
	for name, tc := range map[string]struct {
		body any
		part string
	}{
		"a latency-optimized call":         {with("performanceConfig", map[string]any{"latency": "optimized"}), "performanceConfig"},
		"a service tier":                   {with("serviceTier", map[string]any{"type": "priority"}), "serviceTier"},
		"a guardrail":                      {with("guardrailConfig", map[string]any{"guardrailIdentifier": "g"}), "guardrailConfig"},
		"a cache point in the system":      {cached, "cachePoint"},
		"a cache point in the tools":       {cachedTool, "cachePoint"},
		"a cache point in a message":       {cachedMessage, "cachePoint"},
		"no messages":                      {map[string]any{"system": []any{}}, "messages"},
		"a body that is not JSON":          {"{not json", "JSON"},
		"a body that is not an object":     {"[1, 2]", "JSON"},
		"maxTokens of 0":                   {with("inferenceConfig", map[string]any{"maxTokens": 0}), "maxTokens"},
		"maxTokens that is not a number":   {with("inferenceConfig", map[string]any{"maxTokens": "many"}), "maxTokens"},
		"maxTokens with a fraction":        {with("inferenceConfig", map[string]any{"maxTokens": 10.5}), "maxTokens"},
		"an inferenceConfig not an object": {with("inferenceConfig", []any{1}), "inferenceConfig"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, 1.00, 2_000)
			r.refused(r.call(haiku, "converse", tc.body), http.StatusBadRequest, "ValidationException", tc.part)
		})
	}
}

func TestOnlyConverseAndConverseStreamAreForwarded(t *testing.T) {
	r := newRig(t, 1.00, 2_000)
	for _, op := range []string{"invoke", "invoke-with-response-stream", "count-tokens", "async-invoke"} {
		r.refused(r.call(haiku, op, question(100)), http.StatusForbidden, "AccessDeniedException", "Converse")
	}
	if n := len(r.fake.Calls()); n != 0 {
		t.Fatalf("%d calls reached Bedrock", n)
	}
	resp, err := http.Get(r.hop.URL + "/model/" + haiku + "/converse")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET of a model path answered %d", resp.StatusCode)
	}
}

func TestACallBedrockRefusesIsPassedBackAndSpendsNothing(t *testing.T) {
	r := newRig(t, 1.00, 2_000)
	r.fake.ModelStatus = http.StatusTooManyRequests
	a := r.call(haiku, "converse", question(100))
	if a.status != http.StatusTooManyRequests || a.errorType != "ThrottlingException" || !strings.Contains(a.message(t), "Too many requests") {
		t.Fatalf("reply %d %s %s, want Bedrock's own refusal", a.status, a.errorType, a.body)
	}
	if s := r.state(); s.Spent != 0 || s.Reserved != 0 {
		t.Fatalf("ledger %+v after a call Bedrock did not bill", s)
	}
	if line := r.logLine("model_call"); line["outcome"] != "released" || line["status"] != 429.0 {
		t.Fatalf("log line %v", line)
	}
}

func TestAReplyWithNoUsageCountsTheWholeReservation(t *testing.T) {
	for _, op := range []string{"converse", "converse-stream"} {
		t.Run(op, func(t *testing.T) {
			r := newRig(t, 1.00, 2_000)
			r.fake.NoUsage = true
			if a := r.call(haiku, op, question(1_000)); a.status != http.StatusOK {
				t.Fatalf("reply %d %s", a.status, a.body)
			}
			if s := r.state(); s.Spent != 7_000_000 || s.Reserved != 0 {
				t.Fatalf("ledger %+v, want the whole $0.007 reservation spent", s)
			}
			if line := r.logLine("model_call"); line["outcome"] != "forfeited" || line["level"] != "ERROR" {
				t.Fatalf("log line %v", line)
			}
		})
	}
}

// unsent fails every request whose path ends in suffix before any of it is written, as a refused
// connection does.
type unsent struct {
	suffix string
	next   http.RoundTripper
}

func (u unsent) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.HasSuffix(req.URL.Path, u.suffix) {
		return nil, fmt.Errorf("dial tcp: connection refused")
	}
	return u.next.RoundTrip(req)
}

func TestAModelCallThatNeverLeftSpendsNothing(t *testing.T) {
	r := newRig(t, 1.00, 2_000)
	client := r.hop.Config.Handler.(*Hop).bedrock.http
	client.Transport = unsent{suffix: "/converse", next: client.Transport}
	a := r.call(haiku, "converse", question(100))
	if a.status != http.StatusServiceUnavailable || a.errorType != "ServiceUnavailableException" {
		t.Fatalf("reply %d %s %s", a.status, a.errorType, a.body)
	}
	if s := r.state(); s.Spent != 0 || s.Reserved != 0 {
		t.Fatalf("ledger %+v: a request that never left was counted as spent", s)
	}
	if line := r.logLine("model_call"); line["outcome"] != "released" {
		t.Fatalf("log line %v", line)
	}
}

func TestAModelCallThatLeftAndGotNoReplyCountsTheWholeReservation(t *testing.T) {
	r := newRig(t, 1.00, 2_000)
	r.fake.DropModelCalls = true
	a := r.call(haiku, "converse", question(1_000))
	if a.status != http.StatusServiceUnavailable || a.errorType != "ServiceUnavailableException" {
		t.Fatalf("reply %d %s %s", a.status, a.errorType, a.body)
	}
	// Bedrock had the request, so it may have run and billed the call.
	if s := r.state(); s.Spent != 7_000_000 || s.Reserved != 0 {
		t.Fatalf("ledger %+v, want the whole $0.007 reservation spent", s)
	}
	if line := r.logLine("model_call"); line["outcome"] != "forfeited" || line["level"] != "ERROR" {
		t.Fatalf("log line %v", line)
	}
}

func TestAStreamIsPassedThroughAndSettledToItsMetadata(t *testing.T) {
	r := newRig(t, 0.01, 2_000)
	a := r.call(haiku, "converse-stream", question(4_000))
	if a.status != http.StatusOK {
		t.Fatalf("reply %d %s", a.status, a.body)
	}
	if got := r.fake.ModelCalls()[0]; got.Op != "converse-stream" || got.MaxTokens() != 1_600 {
		t.Fatalf("model call %+v, want a stream capped at 1,600 max tokens", got)
	}
	var kinds []string
	dec, body := eventstream.NewDecoder(), bytes.NewReader(a.body)
	for body.Len() > 0 {
		msg, err := dec.Decode(body, nil)
		if err != nil {
			t.Fatalf("the stream the hop sent does not decode: %v", err)
		}
		kinds = append(kinds, msg.Headers.Get(":event-type").String())
	}
	if got := strings.Join(kinds, " "); got != "messageStart contentBlockDelta contentBlockStop messageStop metadata" {
		t.Fatalf("events %q", got)
	}
	if s := r.state(); s.Spent != 10_000_000 || s.Reserved != 0 || s.OutputTokens != 1_600 {
		t.Fatalf("ledger %+v, want the stream's reported usage", s)
	}
}

func TestCacheTokensAreSettledAtTheInputPrice(t *testing.T) {
	u := usage{InputTokens: 100, OutputTokens: 10, CacheReadInputTokens: 900, CacheWriteInputTokens: 50}
	if got := u.ledger(); got != (budget.Usage{In: 1_050, Out: 10}) {
		t.Fatalf("usage %+v settles as %+v", u, got)
	}
}

func TestEveryCallToBedrockIsSignedForTheRegion(t *testing.T) {
	r := newRig(t, 1.00, 2_000)
	r.fake.Profiles[appProfile] = []string{haikuARN}
	r.call(appProfile, "converse", question(100))
	calls := r.fake.Calls()
	if len(calls) != 3 {
		t.Fatalf("%d calls, want a profile lookup, a count and a model call", len(calls))
	}
	for _, c := range calls {
		if !strings.HasPrefix(c.Authorization, "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/") ||
			!strings.Contains(c.Authorization, "/us-west-2/bedrock/aws4_request") {
			t.Errorf("%s was sent with Authorization %q", c.Op, c.Authorization)
		}
	}
}

func TestBudgetReportsTheLedgerAndHealthzAnswers(t *testing.T) {
	r := newRig(t, 0.5, 2_000)
	r.fake.Output = func(int64) int64 { return 120 }
	r.call(haiku, "converse", question(1_000))
	resp, err := http.Get(r.hop.URL + "/budget")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got map[string]float64
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{"cap_usd": 0.5, "spent_usd": 0.0026, "reserved_usd": 0, "requests": 1, "input_tokens": 2000, "output_tokens": 120}
	for k, v := range want {
		if math.Abs(got[k]-v) > 1e-12 {
			t.Errorf("/budget %s = %v, want %v (all: %v)", k, got[k], v, got)
		}
	}
	health, err := http.Get(r.hop.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	health.Body.Close()
	if health.StatusCode != http.StatusOK {
		t.Fatalf("/healthz answered %d", health.StatusCode)
	}
}
