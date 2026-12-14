// ABOUTME: End-to-end tests of the built budget-hop binary against a stand-in Bedrock: requests that try
// ABOUTME: to pass the cap, counts that fail, spend across a kill, a bad start, and count-latency.
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/peopleforrester/guard-proxy-agenticburn/internal/hop/hoptest"
)

var binary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "budget-hop-e2e")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "budget-hop")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		panic(fmt.Sprintf("build: %v\n%s", err, out))
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

const (
	haiku        = "anthropic.claude-haiku-4-5-20251001-v1:0"
	haikuProfile = "us.anthropic.claude-haiku-4-5-20251001-v1:0"
	// Haiku's prices in nano-dollars per token: $0.001 and $0.005 per 1,000.
	nanoIn, nanoOut = 1_000, 5_000
)

// listeningOn matches the message the binary logs once it has bound its port.
var listeningOn = regexp.MustCompile(`^listening on (127\.0\.0\.1:\d+),`)

// syncBuffer is the process's output, written by exec's copying goroutine while a test may read it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// records is every JSON log line the process has written whose event is event.
func (b *syncBuffer) records(event string) []map[string]any {
	var out []map[string]any
	for _, line := range strings.Split(b.String(), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) == nil && rec["event"] == event {
			out = append(out, rec)
		}
	}
	return out
}

// env is the environment every run of the binary gets: static credentials and no other AWS source.
func env(t *testing.T) []string {
	return []string{"AWS_ACCESS_KEY_ID=AKIDEXAMPLE", "AWS_SECRET_ACCESS_KEY=secret", "AWS_EC2_METADATA_DISABLED=true",
		"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
}

// writeConfig writes a hop config that calls fake, keeps its ledger at store, and caps spend at capUSD.
func writeConfig(t *testing.T, fake *hoptest.Fake, store string, capUSD float64) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hop.yaml")
	yaml := fmt.Sprintf(`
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
`, store, capUSD, fake.URL, fake.URL, haiku)
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// hopProcess is a running binary.
type hopProcess struct {
	t      *testing.T
	addr   string
	cmd    *exec.Cmd
	output *syncBuffer
}

// start runs the binary on a port it binds itself, reads that port from its log, and waits until it
// answers /healthz there.
func start(t *testing.T, configPath string) *hopProcess {
	t.Helper()
	p := &hopProcess{t: t, output: &syncBuffer{}}
	p.cmd = exec.Command(binary, "--config", configPath)
	p.cmd.Env = env(t)
	p.cmd.Stdout, p.cmd.Stderr = p.output, p.output
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.cmd.Process.Kill(); _, _ = p.cmd.Process.Wait() })
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		for _, line := range strings.Split(p.output.String(), "\n") {
			var rec struct {
				Message string `json:"message"`
			}
			if json.Unmarshal([]byte(line), &rec) != nil {
				continue
			}
			if m := listeningOn.FindStringSubmatch(rec.Message); m != nil {
				p.addr = m[1]
			}
		}
		if p.addr != "" {
			if r, err := http.Get("http://" + p.addr + "/healthz"); err == nil {
				r.Body.Close()
				return p
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the hop did not start:\n%s", p.output)
	return nil
}

// kill stops the process at once, as a crash or an OOM kill does, with no chance to settle or flush.
func (p *hopProcess) kill() {
	p.t.Helper()
	if err := p.cmd.Process.Kill(); err != nil {
		p.t.Fatal(err)
	}
	_ = p.cmd.Wait()
}

// converse sends one Converse request for model that asks for maxTokens, and returns the reply's status
// and error type.
func (p *hopProcess) converse(model string, maxTokens int) (int, string) {
	body := fmt.Sprintf(`{"messages":[{"role":"user","content":[{"text":"What is in a burrito?"}]}],"inferenceConfig":{"maxTokens":%d}}`, maxTokens)
	resp, err := http.Post("http://"+p.addr+"/model/"+strings.ReplaceAll(model, ":", "%3A")+"/converse", "application/json", strings.NewReader(body))
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, resp.Header.Get("x-amzn-ErrorType")
}

// waitForModelCall returns once a call has reached the model.
func (p *hopProcess) waitForModelCall(fake *hoptest.Fake) {
	p.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for len(fake.ModelCalls()) == 0 {
		if time.Now().After(deadline) {
			p.t.Fatalf("the call never reached the model:\n%s", p.output)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// budgetState is GET /budget.
type budgetState struct {
	Cap      float64 `json:"cap_usd"`
	Spent    float64 `json:"spent_usd"`
	Reserved float64 `json:"reserved_usd"`
	Requests int64   `json:"requests"`
}

func (p *hopProcess) budget() budgetState {
	p.t.Helper()
	resp, err := http.Get("http://" + p.addr + "/budget")
	if err != nil {
		p.t.Fatal(err)
	}
	defer resp.Body.Close()
	var s budgetState
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		p.t.Fatal(err)
	}
	return s
}

// nano is usd in whole nano-dollars, so amounts the hop reports compare exactly.
func nano(usd float64) int64 { return int64(usd*1e9 + 0.5) }

// billed is what the model calls the fake received cost at Haiku's prices, in nano-dollars: the fake
// counts every request as inputTokens and writes every output token a call allowed.
func billed(fake *hoptest.Fake, inputTokens int64) int64 {
	var total int64
	for _, c := range fake.ModelCalls() {
		total += inputTokens*nanoIn + c.MaxTokens()*nanoOut
	}
	return total
}

// Twelve requests arrive together, each for 1,000 input tokens and 2,000 output tokens: $0.011 apiece and
// $0.132 in all against a $0.05 cap. The model writes every token it is allowed. What Bedrock would bill,
// worked out from the calls that reached it, must never pass the cap.
func TestRequestsWhoseUncappedCostWouldPassTheCapNeverSpendPastIt(t *testing.T) {
	const capUSD, inputTokens = 0.05, 1_000
	fake := hoptest.New(inputTokens)
	defer fake.Close()
	p := start(t, writeConfig(t, fake, filepath.Join(t.TempDir(), "budget.db"), capUSD))

	var wg sync.WaitGroup
	statuses := make([]int, 12)
	kinds := make([]string, 12)
	for i := range statuses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses[i], kinds[i] = p.converse(haikuProfile, 2_000)
		}()
	}
	wg.Wait()

	served, refused := 0, 0
	for i, status := range statuses {
		switch {
		case status == http.StatusOK:
			served++
		case status == http.StatusBadRequest && kinds[i] == "ServiceQuotaExceededException":
			refused++
		default:
			t.Errorf("request %d answered %d %s", i, status, kinds[i])
		}
	}
	calls := fake.ModelCalls()
	if served != len(calls) || served+refused != 12 || refused == 0 {
		t.Fatalf("served %d, refused %d, %d calls reached the model", served, refused, len(calls))
	}
	spent := billed(fake, inputTokens)
	if spent > nano(capUSD) {
		t.Fatalf("the calls that reached the model cost %d nano-dollars, past the cap of %d", spent, nano(capUSD))
	}
	// Four calls fit whole ($0.044). The fifth is capped to the 1,000 output tokens the last $0.006 buys.
	capped := 0
	for _, c := range calls {
		if got := c.MaxTokens(); got < 2_000 {
			capped++
			if got != 1_000 {
				t.Errorf("a call was capped to maxTokens %d, want 1,000", got)
			}
		}
	}
	if len(calls) != 5 || capped != 1 || spent != nano(capUSD) {
		t.Fatalf("%d calls, %d of them capped, costing %d: want 5 calls, one capped, the whole cap spent", len(calls), capped, spent)
	}
	state := p.budget()
	if nano(state.Spent) != spent || state.Reserved != 0 || state.Requests != 5 {
		t.Fatalf("/budget %+v, want the %d nano-dollars the model calls cost", state, spent)
	}
	// With the cap spent, nothing more reaches the model.
	if status, kind := p.converse(haikuProfile, 1); status != http.StatusBadRequest || kind != "ServiceQuotaExceededException" {
		t.Fatalf("after the cap a request answered %d %s", status, kind)
	}
	if len(fake.ModelCalls()) != 5 {
		t.Fatal("a request reached the model after the cap was spent")
	}
	if n := len(p.output.records("model_refused")); n != refused+1 {
		t.Fatalf("%d model_refused log lines for %d refusals", n, refused+1)
	}
}

func TestACountThatFailsOrTimesOutIsRefusedAndNeverReachesTheModel(t *testing.T) {
	fake := hoptest.New(1_000)
	defer fake.Close()
	p := start(t, writeConfig(t, fake, filepath.Join(t.TempDir(), "budget.db"), 1.00))

	fake.Set(func(f *hoptest.Fake) { f.CountStatus = http.StatusInternalServerError })
	if status, kind := p.converse(haikuProfile, 100); status != http.StatusServiceUnavailable || kind != "ServiceUnavailableException" {
		t.Fatalf("with CountTokens failing the hop answered %d %s", status, kind)
	}
	// The config's count_timeout is 300 ms.
	fake.Set(func(f *hoptest.Fake) { f.CountStatus, f.CountDelay = 0, 10*time.Second })
	started := time.Now()
	if status, kind := p.converse(haikuProfile, 100); status != http.StatusServiceUnavailable || kind != "ServiceUnavailableException" {
		t.Fatalf("with CountTokens hanging the hop answered %d %s", status, kind)
	}
	// Seconds of slack for a busy host; a hop that waited the count out would take the whole 10 s.
	if waited := time.Since(started); waited > 5*time.Second {
		t.Fatalf("the hop waited %v for a count bounded at 300 ms", waited)
	}
	// Bedrock refuses to count Nova, and the hop has no prices for it either.
	if status, kind := p.converse("us.amazon.nova-pro-v1:0", 100); status != http.StatusBadRequest || kind != "ValidationException" {
		t.Fatalf("for a model with no prices the hop answered %d %s", status, kind)
	}

	if calls := fake.ModelCalls(); len(calls) != 0 {
		t.Fatalf("%d requests reached the model without a count", len(calls))
	}
	if state := p.budget(); state.Spent != 0 || state.Reserved != 0 {
		t.Fatalf("/budget %+v after three refusals", state)
	}
	reasons := []string{}
	for _, rec := range p.output.records("model_refused") {
		reasons = append(reasons, rec["reason"].(string))
	}
	if got := strings.Join(reasons, " "); got != "count_failed count_failed no_prices" {
		t.Fatalf("refusal reasons %q", got)
	}
	// Once CountTokens answers again, so does the hop.
	fake.Set(func(f *hoptest.Fake) { f.CountDelay = 0 })
	if status, kind := p.converse(haikuProfile, 100); status != http.StatusOK {
		t.Fatalf("with CountTokens back the hop answered %d %s", status, kind)
	}
}

func TestSettledSpendSurvivesAKillAndStillCountsAgainstTheCap(t *testing.T) {
	const capUSD, inputTokens = 0.02, 1_000
	fake := hoptest.New(inputTokens)
	defer fake.Close()
	// The model writes 200 tokens a call: $0.001 in and $0.001 out.
	fake.Output = func(int64) int64 { return 200 }
	configPath := writeConfig(t, fake, filepath.Join(t.TempDir(), "budget.db"), capUSD)

	p := start(t, configPath)
	for i := range 3 {
		if status, kind := p.converse(haikuProfile, 400); status != http.StatusOK {
			t.Fatalf("call %d answered %d %s", i, status, kind)
		}
	}
	before := p.budget()
	if nano(before.Spent) != 6_000_000 || before.Requests != 3 {
		t.Fatalf("/budget %+v, want $0.006 settled over 3 calls", before)
	}
	p.kill()

	again := start(t, configPath)
	if after := again.budget(); after != before {
		t.Fatalf("after a kill /budget is %+v, want %+v", after, before)
	}
	if n := len(again.output.records("budget_recovered")); n != 0 {
		t.Fatalf("a kill with no call in flight recovered %d reservations", n)
	}
	// The $0.014 left buys seven more $0.002 calls and no eighth: the first three still count.
	served := 0
	for range 10 {
		if status, _ := again.converse(haikuProfile, 200); status == http.StatusOK {
			served++
		}
	}
	if served != 7 || nano(again.budget().Spent) != nano(capUSD) {
		t.Fatalf("after the restart %d calls were served and /budget is %+v", served, again.budget())
	}
}

func TestACallInFlightAtAKillCountsInFullAfterTheRestart(t *testing.T) {
	fake := hoptest.New(1_000)
	defer fake.Close()
	fake.ModelDelay = 30 * time.Second
	configPath := writeConfig(t, fake, filepath.Join(t.TempDir(), "budget.db"), 1.00)

	p := start(t, configPath)
	go p.converse(haikuProfile, 400)
	p.waitForModelCall(fake)
	// 1,000 in and 400 max tokens are held: $0.001 plus $0.002.
	if held := p.budget(); nano(held.Reserved) != 3_000_000 || held.Spent != 0 {
		t.Fatalf("/budget %+v while the call is in flight", held)
	}
	p.kill()

	again := start(t, configPath)
	if after := again.budget(); nano(after.Spent) != 3_000_000 || after.Reserved != 0 || after.Requests != 1 {
		t.Fatalf("after the kill /budget is %+v, want the $0.003 reservation counted as spent", after)
	}
	recovered := again.output.records("budget_recovered")
	if len(recovered) != 1 || recovered[0]["level"] != "WARNING" || recovered[0]["recovered_usd"] != 0.003 {
		t.Fatalf("budget_recovered log lines %v", recovered)
	}
}

func TestABadStartExitsBeforeThePortIsBound(t *testing.T) {
	fake := hoptest.New(1_000)
	defer fake.Close()
	store := filepath.Join(t.TempDir(), "budget.db")
	good := writeConfig(t, fake, store, 1.00)
	holder := start(t, good)

	run := func(environ []string, args ...string) string {
		t.Helper()
		cmd := exec.Command(binary, args...)
		cmd.Env = environ
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 {
			t.Fatalf("%v exited with %v, want status 1:\n%s", args, err, out)
		}
		if strings.Contains(string(out), "listening on") {
			t.Fatalf("%v bound a port before it failed:\n%s", args, out)
		}
		return string(out)
	}
	noCredentials := []string{"AWS_EC2_METADATA_DISABLED=true", "HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	for name, tc := range map[string]struct {
		environ []string
		args    []string
		want    string
	}{
		"no config":                      {env(t), nil, "--config is required"},
		"a stray argument":               {env(t), []string{"--config", good, "extra"}, "unexpected arguments"},
		"a store held by a running hop":  {env(t), []string{"--config", good}, "held by another process"},
		"no AWS credentials":             {noCredentials, []string{"--config", writeConfig(t, fake, filepath.Join(t.TempDir(), "b.db"), 1)}, "no AWS credentials"},
		"a store in a missing directory": {env(t), []string{"--config", writeConfig(t, fake, filepath.Join(t.TempDir(), "missing", "b.db"), 1)}, "budget ledger"},
	} {
		t.Run(name, func(t *testing.T) {
			if out := run(tc.environ, tc.args...); !strings.Contains(out, "budget-hop: ") || !strings.Contains(out, tc.want) {
				t.Fatalf("output %q, want one naming %q", out, tc.want)
			}
		})
	}
	// The refused starts left the running hop's ledger alone.
	if status, kind := holder.converse(haikuProfile, 100); status != http.StatusOK {
		t.Fatalf("the running hop answered %d %s", status, kind)
	}
}

func TestSIGTERMLetsACallInFlightSettleBeforeTheProcessExits(t *testing.T) {
	fake := hoptest.New(1_000)
	defer fake.Close()
	fake.ModelDelay = 500 * time.Millisecond
	fake.Output = func(int64) int64 { return 200 }
	configPath := writeConfig(t, fake, filepath.Join(t.TempDir(), "budget.db"), 1.00)
	p := start(t, configPath)

	status := make(chan int, 1)
	go func() { s, _ := p.converse(haikuProfile, 400); status <- s }()
	p.waitForModelCall(fake)
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if got := <-status; got != http.StatusOK {
		t.Fatalf("the call in flight at SIGTERM answered %d", got)
	}
	if err := p.cmd.Wait(); err != nil {
		t.Fatalf("the hop exited with %v after SIGTERM:\n%s", err, p.output)
	}
	// The call settled to its usage, not to its whole reservation: nothing was left open.
	again := start(t, configPath)
	if after := again.budget(); nano(after.Spent) != 2_000_000 || len(again.output.records("budget_recovered")) != 0 {
		t.Fatalf("after a drained stop /budget is %+v", after)
	}
}

func TestCountLatencyMeasuresCountTokensFromTheHopsOwnProcess(t *testing.T) {
	fake := hoptest.New(1_234)
	defer fake.Close()
	configPath := writeConfig(t, fake, filepath.Join(t.TempDir(), "budget.db"), 1.00)
	cmd := exec.Command(binary, "count-latency", "--config", configPath, "--model", haikuProfile, "--calls", "5")
	cmd.Env = env(t)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("count-latency: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 6 || !strings.HasPrefix(lines[0], "[1/5] cold ") || !strings.HasPrefix(lines[4], "[5/5] warm ") {
		t.Fatalf("output:\n%s", out)
	}
	summary := regexp.MustCompile(`^CountTokens for us\.anthropic\.claude-haiku-4-5-20251001-v1:0, counted as anthropic\.claude-haiku-4-5-20251001-v1:0 \(1234 input tokens\): cold [0-9.]+ ms; 4 warm calls p50 [0-9.]+ ms, p95 [0-9.]+ ms, max [0-9.]+ ms$`)
	if !summary.MatchString(lines[5]) {
		t.Fatalf("summary %q", lines[5])
	}
	counts := fake.Calls("count-tokens")
	if len(counts) != 5 || counts[0].ModelID != haiku || len(fake.ModelCalls()) != 0 {
		t.Fatalf("%d counts (first as %q) and %d model calls, want 5 counts of the base model and no model call", len(counts), counts[0].ModelID, len(fake.ModelCalls()))
	}

	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"no model":               {[]string{"--config", configPath}, "--model is required"},
		"a model with no prices": {[]string{"--config", configPath, "--model", "us.amazon.nova-pro-v1:0"}, "no prices"},
		"one call":               {[]string{"--config", configPath, "--model", haiku, "--calls", "1"}, "at least 2 calls"},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command(binary, append([]string{"count-latency"}, tc.args...)...)
			cmd.Env = env(t)
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), tc.want) {
				t.Fatalf("exited with %v and wrote %q, want a failure naming %q", err, out, tc.want)
			}
		})
	}
}
