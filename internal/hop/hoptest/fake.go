// ABOUTME: A stand-in for Bedrock that the budget hop's tests run against: CountTokens, Converse,
// ABOUTME: ConverseStream and GetInferenceProfile over HTTP, recording every call it is sent.
// SPDX-License-Identifier: Apache-2.0
package hoptest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
)

// Call is one request the fake received.
type Call struct {
	// Op is count-tokens, converse, converse-stream or inference-profile.
	Op string
	// ModelID is the model or profile the path named, unescaped.
	ModelID string
	// Body is the request body, decoded.
	Body map[string]any
	// Authorization is the request's Authorization header.
	Authorization string
}

// Fake is a Bedrock endpoint for tests. Set its fields before the first request, or through Set.
type Fake struct {
	*httptest.Server

	mu sync.Mutex
	// InputTokens is what CountTokens answers and what a reply's usage reports as input.
	InputTokens int64
	// UsageInput, when above 0, is what a reply's usage reports as input instead of InputTokens.
	UsageInput int64
	// Output is how many tokens the model writes for a call that allowed maxTokens. Left nil, the model
	// writes every token it was allowed, the most a call can cost.
	Output func(maxTokens int64) int64
	// CountStatus, when not 0, is the status CountTokens fails with.
	CountStatus int
	// CountDelay is how long CountTokens waits before it answers.
	CountDelay time.Duration
	// Uncountable lists the model ids CountTokens refuses, as Bedrock refuses Nova and profile ids.
	Uncountable map[string]bool
	// ModelStatus, when not 0, is the status Converse and ConverseStream fail with.
	ModelStatus int
	// NoUsage leaves the usage out of a reply: the stream ends before its metadata event.
	NoUsage bool
	// ModelDelay is how long Converse and ConverseStream wait before they answer.
	ModelDelay time.Duration
	// DropModelCalls closes the connection of a Converse or ConverseStream request without a reply.
	DropModelCalls bool
	// Profiles maps an application inference profile's ARN to the model ARNs it routes to.
	Profiles map[string][]string
	calls    []Call
}

// New starts a fake that counts every request as inputTokens.
func New(inputTokens int64) *Fake {
	f := &Fake{InputTokens: inputTokens, Uncountable: map[string]bool{}, Profiles: map[string][]string{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	return f
}

// Set changes the fake's fields under its lock, for a test that changes them between requests.
func (f *Fake) Set(change func(f *Fake)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

// Calls is every request received so far whose Op is one of ops, or all of them for no ops.
func (f *Fake) Calls(ops ...string) []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Call
	for _, c := range f.calls {
		if len(ops) == 0 {
			out = append(out, c)
		}
		for _, op := range ops {
			if c.Op == op {
				out = append(out, c)
			}
		}
	}
	return out
}

// ModelCalls is every Converse and ConverseStream request received so far.
func (f *Fake) ModelCalls() []Call { return f.Calls("converse", "converse-stream") }

// MaxTokens is the inferenceConfig.maxTokens a recorded model call carried, or 0 for none.
func (c Call) MaxTokens() int64 {
	cfg, _ := c.Body["inferenceConfig"].(map[string]any)
	n, _ := cfg["maxTokens"].(float64)
	return int64(n)
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.EscapedPath()
	if rest, ok := strings.CutPrefix(path, "/inference-profiles/"); ok && r.Method == http.MethodGet {
		f.profile(w, r, unescape(rest))
		return
	}
	rest, ok := strings.CutPrefix(path, "/model/")
	cut := strings.LastIndex(rest, "/")
	if !ok || cut < 0 || r.Method != http.MethodPost {
		fail(w, http.StatusNotFound, "UnknownOperationException", "no such operation: "+path)
		return
	}
	call := Call{Op: rest[cut+1:], ModelID: unescape(rest[:cut]), Authorization: r.Header.Get("Authorization")}
	if err := json.NewDecoder(r.Body).Decode(&call.Body); err != nil {
		fail(w, http.StatusBadRequest, "SerializationException", err.Error())
		return
	}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	delay, countStatus, modelStatus, noUsage, drop := f.CountDelay, f.CountStatus, f.ModelStatus, f.NoUsage, f.DropModelCalls
	uncountable := f.Uncountable[call.ModelID]
	in, output := f.InputTokens, f.Output
	if f.UsageInput > 0 {
		in = f.UsageInput
	}
	counted, modelDelay := f.InputTokens, f.ModelDelay
	f.mu.Unlock()

	if call.Op == "count-tokens" {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
		switch {
		case countStatus != 0:
			fail(w, countStatus, "InternalServerException", "the count failed")
		case uncountable:
			fail(w, http.StatusBadRequest, "ValidationException", "The provided model doesn't support counting tokens.")
		default:
			reply(w, map[string]any{"inputTokens": counted})
		}
		return
	}
	select {
	case <-time.After(modelDelay):
	case <-r.Context().Done():
		return
	}
	if drop {
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			_ = conn.Close()
		}
		return
	}
	if modelStatus != 0 {
		fail(w, modelStatus, "ThrottlingException", "Too many requests, please wait before trying again.")
		return
	}
	out := call.MaxTokens()
	if output != nil {
		out = output(out)
	}
	usage := map[string]any{"inputTokens": in, "outputTokens": out, "totalTokens": in + out}
	switch call.Op {
	case "converse":
		body := map[string]any{
			"output":     map[string]any{"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"text": "A burrito."}}}},
			"stopReason": "end_turn",
			"metrics":    map[string]any{"latencyMs": 12},
		}
		if !noUsage {
			body["usage"] = usage
		}
		reply(w, body)
	case "converse-stream":
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		event(w, "messageStart", map[string]any{"role": "assistant"})
		event(w, "contentBlockDelta", map[string]any{"contentBlockIndex": 0, "delta": map[string]any{"text": "A burrito."}})
		event(w, "contentBlockStop", map[string]any{"contentBlockIndex": 0})
		event(w, "messageStop", map[string]any{"stopReason": "end_turn"})
		if !noUsage {
			event(w, "metadata", map[string]any{"usage": usage, "metrics": map[string]any{"latencyMs": 12}})
		}
	default:
		fail(w, http.StatusNotFound, "UnknownOperationException", "no such operation: "+call.Op)
	}
}

func (f *Fake) profile(w http.ResponseWriter, r *http.Request, id string) {
	f.mu.Lock()
	f.calls = append(f.calls, Call{Op: "inference-profile", ModelID: id, Authorization: r.Header.Get("Authorization")})
	arns, known := f.Profiles[id]
	f.mu.Unlock()
	if !known {
		fail(w, http.StatusNotFound, "ResourceNotFoundException", "no such inference profile")
		return
	}
	models := []map[string]string{}
	for _, arn := range arns {
		models = append(models, map[string]string{"modelArn": arn})
	}
	reply(w, map[string]any{"inferenceProfileArn": id, "status": "ACTIVE", "type": "APPLICATION", "models": models})
}

func unescape(s string) string {
	u, err := url.PathUnescape(s)
	if err != nil {
		return s
	}
	return u
}

func reply(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("x-amzn-RequestId", "fake-request")
	_ = json.NewEncoder(w).Encode(body)
}

func fail(w http.ResponseWriter, status int, kind, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("x-amzn-ErrorType", kind)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": message})
}

// event writes one ConverseStream event in the event stream encoding Bedrock uses, and flushes it.
func event(w http.ResponseWriter, kind string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		panic(fmt.Sprintf("hoptest: %v", err))
	}
	msg := eventstream.Message{Payload: raw}
	msg.Headers.Set(":message-type", eventstream.StringValue("event"))
	msg.Headers.Set(":event-type", eventstream.StringValue(kind))
	msg.Headers.Set(":content-type", eventstream.StringValue("application/json"))
	if err := eventstream.NewEncoder().Encode(w, msg); err != nil {
		return
	}
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
}
