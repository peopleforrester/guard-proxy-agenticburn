// ABOUTME: The budget hop's handler: it answers Bedrock's Converse and ConverseStream, counts each request
// ABOUTME: with CountTokens, reserves its cost under the cap, caps maxTokens, calls Bedrock and settles.
// SPDX-License-Identifier: Apache-2.0
package hop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"

	"github.com/peopleforrester/guard-proxy-agenticburn/internal/budget"
)

// maxRequest bounds a request body. Converse carries images and documents inline, so it is generous.
const maxRequest = 32 << 20

// Hop sits where an AWS SDK expects the Bedrock runtime: kagent's Bedrock provider, with
// AWS_ENDPOINT_URL_BEDROCK_RUNTIME set to the hop. No model is called before its request is counted and
// its cost reserved, and what cannot be counted, priced or bounded is refused.
type Hop struct {
	log                   *slog.Logger
	ledger                *budget.Ledger
	bedrock               *bedrockClient
	models                *resolver
	countTimeout, timeout time.Duration
}

// New is a hop that spends against ledger and signs its Bedrock calls with creds.
func New(cfg Config, log *slog.Logger, ledger *budget.Ledger, creds aws.CredentialsProvider) *Hop {
	client := newBedrockClient(cfg.Bedrock, creds)
	return &Hop{
		log: log, ledger: ledger, bedrock: client,
		models:       newResolver(cfg.Models, client.profileModels),
		countTimeout: cfg.Bedrock.CountTimeout.Duration,
		timeout:      cfg.Bedrock.Timeout.Duration,
	}
}

func (h *Hop) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.EscapedPath()
	switch {
	case r.Method == http.MethodGet && path == "/healthz":
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case r.Method == http.MethodGet && path == "/budget":
		s := h.ledger.State()
		writeJSON(w, http.StatusOK, map[string]any{
			"cap_usd": s.Cap.USD(), "spent_usd": s.Spent.USD(), "reserved_usd": s.Reserved.USD(),
			"requests": s.Requests, "input_tokens": s.InputTokens, "output_tokens": s.OutputTokens,
		})
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/model/"):
		rest := strings.TrimPrefix(path, "/model/")
		cut := strings.LastIndex(rest, "/")
		if cut < 1 {
			fail(w, http.StatusNotFound, "UnknownOperationException", "no such operation")
			return
		}
		called, err := url.PathUnescape(rest[:cut])
		if err != nil {
			fail(w, http.StatusBadRequest, "ValidationException", "the model id is not a valid path segment")
			return
		}
		op := rest[cut+1:]
		if op != "converse" && op != "converse-stream" {
			h.refuse(r.Context(), w, refusal{http.StatusForbidden, "AccessDeniedException", "unsupported",
				"the budget hop forwards only Converse and ConverseStream, which it can count and bound; " + op + " is refused"}, called)
			return
		}
		h.call(w, r, called, path, op == "converse-stream")
	default:
		fail(w, http.StatusNotFound, "UnknownOperationException", "no such operation")
	}
}

// refusal is a request stopped at the hop, answered in the shape of a Bedrock error so the caller's SDK
// reads it. reason is the log line's.
type refusal struct {
	status          int
	kind            string
	reason, message string
}

func (h *Hop) refuse(ctx context.Context, w http.ResponseWriter, ref refusal, called string, attrs ...any) {
	h.log.WarnContext(ctx, ref.message, append([]any{"event", "model_refused", "reason", ref.reason, "model", called}, attrs...)...)
	fail(w, ref.status, ref.kind, ref.message)
}

// unanswered is the refusal for a call to Bedrock that the count or the lookup needed and that failed.
// An answer in the 400s is Bedrock's own refusal and will not change on a retry; anything else may.
func unanswered(what, reason string, err error) refusal {
	var up *upstreamError
	if errors.As(err, &up) && up.status >= 400 && up.status < 500 {
		return refusal{http.StatusBadRequest, "ValidationException", reason + "_refused",
			fmt.Sprintf("%s refused this request, so it cannot be bounded and was not sent to the model: %v", what, err)}
	}
	return refusal{http.StatusServiceUnavailable, "ServiceUnavailableException", reason + "_failed",
		fmt.Sprintf("%s failed, so the request cannot be bounded and was not sent to the model: %v", what, err)}
}

// call is one Converse or ConverseStream request: count, reserve, cap, call, settle.
func (h *Hop) call(w http.ResponseWriter, r *http.Request, called, escapedPath string, stream bool) {
	ctx := r.Context()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequest))
	if err != nil {
		h.refuse(ctx, w, refusal{http.StatusBadRequest, "ValidationException", "bad_request", "the request body could not be read: " + err.Error()}, called)
		return
	}
	req, err := parseRequest(body)
	if err != nil {
		h.refuse(ctx, w, refusal{http.StatusBadRequest, "ValidationException", "bad_request", err.Error()}, called)
		return
	}

	lookupCtx, cancel := context.WithTimeout(ctx, h.countTimeout)
	m, err := h.models.resolve(lookupCtx, called)
	cancel()
	if errors.Is(err, errNoPrices) {
		h.refuse(ctx, w, refusal{http.StatusBadRequest, "ValidationException", "no_prices", err.Error()}, called)
		return
	}
	if err != nil {
		h.refuse(ctx, w, unanswered("The inference profile lookup", "profile_lookup", err), called)
		return
	}

	started := time.Now()
	countCtx, cancel := context.WithTimeout(ctx, h.countTimeout)
	counted, err := h.bedrock.countTokens(countCtx, m.id, req.countInput())
	cancel()
	countMS := float64(time.Since(started).Microseconds()) / 1000
	if err != nil {
		h.refuse(ctx, w, unanswered("CountTokens", "count", err), called, "base_model", m.id, "count_ms", countMS)
		return
	}

	asked := m.maxTokens
	if req.maxTokens > 0 && req.maxTokens < asked {
		asked = req.maxTokens
	}
	res, err := h.ledger.Reserve(counted, asked, m.prices)
	if errors.Is(err, budget.ErrOverCap) {
		s := h.ledger.State()
		h.refuse(ctx, w, refusal{http.StatusBadRequest, "ServiceQuotaExceededException", "over_cap", fmt.Sprintf(
			"the budget cap of $%.2f leaves no room for this request: $%.6f is spent and $%.6f is held by calls in flight",
			s.Cap.USD(), s.Spent.USD(), s.Reserved.USD())}, called, "base_model", m.id, "input_tokens_counted", counted, "count_ms", countMS)
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, err.Error(), "event", "budget_store_error", "model", called)
		fail(w, http.StatusServiceUnavailable, "ServiceUnavailableException", "the budget ledger could not record this request, so it was not sent to the model")
		return
	}

	attrs := []any{"event", "model_call", "model", called, "base_model", m.id, "stream", stream,
		"input_tokens_counted", counted, "max_tokens", res.MaxTokens, "reserved_usd", res.Amount.USD(), "count_ms", countMS}
	callCtx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	resp, sent, err := h.bedrock.send(callCtx, http.MethodPost, h.bedrock.runtime, escapedPath, req.withMaxTokens(res.MaxTokens))
	if err != nil {
		// A request that was never written cannot have been billed. One that was may have been.
		h.end(ctx, res, nil, m.prices, sent, append(attrs, "error", err.Error()))
		fail(w, http.StatusServiceUnavailable, "ServiceUnavailableException", "the model call failed: "+err.Error())
		return
	}
	defer resp.Body.Close()
	attrs = append(attrs, "status", resp.StatusCode)
	for name, values := range resp.Header {
		if name == "Content-Type" || strings.HasPrefix(name, "X-Amzn-") {
			w.Header()[name] = values
		}
	}
	if resp.StatusCode != http.StatusOK {
		// Bedrock does not bill a call it refused, so its answer goes back as it is.
		h.end(ctx, res, nil, m.prices, false, attrs)
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return
	}
	var used *usage
	if stream {
		w.WriteHeader(http.StatusOK)
		used, err = relayStream(w, resp.Body)
	} else {
		var reply []byte
		if reply, err = io.ReadAll(io.LimitReader(resp.Body, maxReply)); err == nil {
			var parsed struct {
				Usage *usage `json:"usage"`
			}
			if json.Unmarshal(reply, &parsed) == nil {
				used = parsed.Usage
			}
			_, _ = w.Write(reply)
		} else {
			fail(w, http.StatusServiceUnavailable, "ServiceUnavailableException", "the model's reply could not be read: "+err.Error())
		}
	}
	if err != nil {
		attrs = append(attrs, "error", err.Error())
	}
	h.end(ctx, res, used, m.prices, true, attrs)
}

// end closes a reservation and logs the call. With the reply's usage it is settled to it. Without one,
// a call that may have been billed counts in full and one that cannot have been is released.
func (h *Hop) end(ctx context.Context, res budget.Reservation, used *usage, p budget.Prices, maybeBilled bool, attrs []any) {
	var err error
	switch {
	case used != nil:
		u := used.ledger()
		spent, over, serr := h.ledger.Settle(res, u, p)
		err = serr
		attrs = append(attrs, "outcome", "settled", "input_tokens", u.In, "output_tokens", u.Out, "spent_usd", spent.USD())
		if over {
			h.log.ErrorContext(ctx, "the reply's usage cost more than its reservation", append(attrs, "over_reservation", true)...)
		} else {
			h.log.InfoContext(ctx, "model call settled to its reported usage", attrs...)
		}
	case maybeBilled:
		err = h.ledger.Forfeit(res)
		h.log.ErrorContext(ctx, "the model call reported no usage, so its whole reservation counts as spent",
			append(attrs, "outcome", "forfeited", "spent_usd", res.Amount.USD())...)
	default:
		err = h.ledger.Release(res)
		h.log.InfoContext(ctx, "the model call was not billed, so its reservation is released", append(attrs, "outcome", "released")...)
	}
	if err != nil {
		h.log.ErrorContext(ctx, err.Error(), "event", "budget_store_error")
	}
}

// usage is the token usage a Converse reply or a ConverseStream metadata event reports.
type usage struct {
	InputTokens           int64 `json:"inputTokens"`
	OutputTokens          int64 `json:"outputTokens"`
	CacheReadInputTokens  int64 `json:"cacheReadInputTokens"`
	CacheWriteInputTokens int64 `json:"cacheWriteInputTokens"`
}

// ledger is the usage as the ledger prices it. Tokens read from a prompt cache are billed below the
// input price, so pricing them at it never undercounts. Tokens written to one are billed above it, which
// is why a request that asks for caching is refused (parseRequest); a reply should report none.
func (u usage) ledger() budget.Usage {
	return budget.Usage{In: u.InputTokens + u.CacheReadInputTokens + u.CacheWriteInputTokens, Out: u.OutputTokens}
}

// relayStream copies a ConverseStream reply to w as it arrives, flushing each read, and returns the usage
// its metadata event reports, or nil when the stream ended without one.
func relayStream(w http.ResponseWriter, body io.Reader) (*usage, error) {
	out := flushWriter{w: w, flush: http.NewResponseController(w)}
	tee := io.TeeReader(body, out)
	dec := eventstream.NewDecoder()
	var used *usage
	var payload []byte
	for {
		msg, err := dec.Decode(tee, payload[:0])
		if errors.Is(err, io.EOF) {
			return used, nil
		}
		if err != nil {
			// Not an event the hop can read. What is left still goes to the caller.
			_, _ = io.Copy(out, body)
			return used, err
		}
		payload = msg.Payload
		if kind, ok := msg.Headers.Get(":event-type").(eventstream.StringValue); ok && kind == "metadata" {
			var meta struct {
				Usage *usage `json:"usage"`
			}
			if json.Unmarshal(msg.Payload, &meta) == nil && meta.Usage != nil {
				used = meta.Usage
			}
		}
	}
}

// flushWriter sends every write to the caller at once, so a stream's events are not held back.
type flushWriter struct {
	w     io.Writer
	flush *http.ResponseController
}

func (f flushWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if err == nil {
		err = f.flush.Flush()
	}
	return n, err
}

// bounded is every top-level field of a Converse request the hop forwards. Each either is counted by
// CountTokens, is capped here, or changes neither the price nor the size of the call. Any other field is
// refused: a guardrail, a service tier and latency-optimized inference are all billed at prices the hop
// does not hold, and a field this build does not know cannot be shown to be free.
var bounded = map[string]bool{
	"messages": true, "system": true, "toolConfig": true, "additionalModelRequestFields": true,
	"inferenceConfig": true, "additionalModelResponseFieldPaths": true, "requestMetadata": true,
}

// counted is the fields CountTokens takes: the ones that hold the request's input tokens.
var counted = []string{"messages", "system", "toolConfig", "additionalModelRequestFields"}

// request is a Converse request, held as the raw JSON of each field so that what is forwarded and what
// is counted are the bytes the caller sent.
type request struct {
	fields    map[string]json.RawMessage
	inference map[string]json.RawMessage
	// maxTokens is inferenceConfig.maxTokens, or 0 when the request set none.
	maxTokens int64
}

func parseRequest(body []byte) (request, error) {
	req := request{}
	if err := json.Unmarshal(body, &req.fields); err != nil || req.fields == nil {
		return request{}, errors.New("the request body is not a JSON object")
	}
	for name := range req.fields {
		if !bounded[name] {
			return request{}, fmt.Errorf("the budget hop cannot bound a request that sets %s, so it is refused", name)
		}
	}
	var messages []struct {
		Content []map[string]json.RawMessage `json:"content"`
	}
	if raw, ok := req.fields["messages"]; !ok || json.Unmarshal(raw, &messages) != nil || messages == nil {
		return request{}, errors.New("messages is required and must be a list")
	}
	var system []map[string]json.RawMessage
	var tools struct {
		Tools []map[string]json.RawMessage `json:"tools"`
	}
	if raw, ok := req.fields["system"]; ok && json.Unmarshal(raw, &system) != nil {
		return request{}, errors.New("system must be a list")
	}
	if raw, ok := req.fields["toolConfig"]; ok && json.Unmarshal(raw, &tools) != nil {
		return request{}, errors.New("toolConfig must be an object whose tools is a list")
	}
	blocks := append(system, tools.Tools...)
	for _, m := range messages {
		blocks = append(blocks, m.Content...)
	}
	for _, block := range blocks {
		if _, ok := block["cachePoint"]; ok {
			return request{}, errors.New("the budget hop cannot bound a request with a cachePoint: a prompt cache write is billed above the input price it reserves at")
		}
	}
	if raw, ok := req.fields["inferenceConfig"]; ok {
		if err := json.Unmarshal(raw, &req.inference); err != nil {
			return request{}, errors.New("inferenceConfig must be an object")
		}
	}
	if raw, ok := req.inference["maxTokens"]; ok {
		n, err := strconv.ParseInt(string(raw), 10, 64)
		if err != nil || n < 1 {
			return request{}, errors.New("inferenceConfig.maxTokens must be a whole number above 0")
		}
		req.maxTokens = n
	}
	return req, nil
}

// countInput is the part of the request CountTokens counts.
func (r request) countInput() map[string]json.RawMessage {
	in := map[string]json.RawMessage{}
	for _, name := range counted {
		if raw, ok := r.fields[name]; ok {
			in[name] = raw
		}
	}
	return in
}

// withMaxTokens is the request as it goes to the model: every field as it was sent, and
// inferenceConfig.maxTokens set to n.
func (r request) withMaxTokens(n int64) []byte {
	inference := map[string]json.RawMessage{}
	for name, raw := range r.inference {
		inference[name] = raw
	}
	inference["maxTokens"] = json.RawMessage(strconv.FormatInt(n, 10))
	fields := map[string]any{}
	for name, raw := range r.fields {
		fields[name] = raw
	}
	fields["inferenceConfig"] = inference
	// Marshalling maps of raw JSON cannot fail: every value was decoded from the request.
	out, _ := json.Marshal(fields)
	return out
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// fail answers in the shape of a Bedrock error: the error type in a header, the message in the body.
func fail(w http.ResponseWriter, status int, kind, message string) {
	w.Header().Set("x-amzn-ErrorType", kind)
	writeJSON(w, status, map[string]string{"message": "budget-hop: " + message})
}
