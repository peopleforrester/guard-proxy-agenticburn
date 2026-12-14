# Go gotchas for guard-proxy

Things that are easy to get wrong when working on the Go implementation, each with where it was
checked. Read this before adding a dependency or changing how the proxy talks to the agent.

## Toolchain

- **`go.mod` says `go 1.27.2`, a patch release, on purpose.** 1.27.2 (2026-10-08) carries security
  fixes to `net/http`, `net/textproto` and `crypto/tls`, per the
  [release history](https://go.dev/doc/devel/release) read on 2026-10-14. A machine with 1.27.1
  installed downloads 1.27.2 on first build (`GOTOOLCHAIN=auto`, the default), and `go version`
  then reports go1.27.2. That was observed on 2026-10-14 when 1.27.1 was the local install.

## YAML

- **The import is `go.yaml.in/yaml/v3`, not `gopkg.in/yaml.v3`.** The old `go-yaml/yaml` repository
  is archived. As of 2026-10-14 proxy.golang.org lists `go.yaml.in/yaml/v3` v3.0.5 (2026-07-26) as
  latest.
- **Unknown keys are silently ignored unless `Decoder.KnownFields(true)` is set.** For a guard proxy
  that is the dangerous default: `guards: {ouput: true}` would decode cleanly and leave the output
  guard off. `internal/config` sets it, and a test proves a misspelled nested key fails.
- **One `Decode` reads one document.** A file holding `---` and a second document decodes the first
  and ignores the rest. `internal/config` decodes a second time and refuses anything but `io.EOF`.

## The upstream hop

- **guard-proxy does not use `httputil.ReverseProxy`.** The reference proxy rebuilds the upstream
  request from the body alone and sends only `Content-Type: application/json`, so client
  credentials stop at the proxy. A reverse proxy copies headers by default. If a later milestone
  does adopt it, use `Rewrite`. `Director` is documented as insecure, because hop-by-hop removal
  runs after it and inbound `X-Forwarded-*` headers survive
  ([pkg.go.dev](https://pkg.go.dev/net/http/httputil#ReverseProxy), read 2026-10-14).
- **`http.Client.Timeout` is a total deadline.** It covers connecting, redirects and reading the whole
  body (`go doc net/http Client.Timeout`). Python's `urlopen(timeout=)` sets a socket timeout that
  applies to each blocking operation, so a slow trickle of bytes never trips it. `PROXY_TIMEOUT`
  therefore bounds the whole exchange in Go. That is stricter, and it is the intended reading.
- **The client follows redirects**, up to 10 (`go doc net/http Client.CheckRedirect`). urllib
  follows them too, so behavior matches.
- **gzip is transparent only when Go asked for it.** The transport adds `Accept-Encoding: gzip` and
  decodes the reply itself. Setting that header by hand turns the decoding off
  (`go doc net/http Transport.DisableCompression`).

## Logging

- **`log/slog`'s JSON handler writes `time`, `msg` and `WARN`.** The reference proxy writes
  `timestamp`, `message` and `WARNING`, and Datadog facets key on those. `internal/logging` renames
  them in `ReplaceAttr`. Timestamps are RFC 3339 in UTC, whereas the reference uses Python's
  local-time `formatTime`. Nothing parses the value positionally.

## Telemetry

- **otel-go has no `gen_ai.*` semantic-convention constants.** Checked in PRD #412 against otel-go
  v1.47.0. The attribute names come from `weaver/registry/guard-proxy-spans.yaml` in the workshop
  repository, generated into `internal/telemetry/semconv/attributes_gen.go` by
  `scripts/gen-semconv.sh` (weaver 0.24.2, template in `weaver/templates/registry/go/`). The header
  records the workshop commit it came from. The filter selects the `span.witb.`, `metric.witb.` and
  `registry.witb.` groups, so the cost gauge's `gen_ai.provider.name` and its `aws.bedrock` member come
  from the registry too.
- **The global propagator is a no-op until one is set.** Python's API defaults to tracecontext and
  baggage; Go's does not, so without `otel.SetTextMapPropagator` a caller's `traceparent` would neither
  join the server span nor reach the agent. `telemetry.Setup` sets it even when export is off.
- **The OTLP exporters read the process environment themselves.** `otlptracehttp.New` and
  `otlpmetrichttp.New` take the endpoint, headers and timeouts from `OTEL_EXPORTER_OTLP_*`, so the
  enable decision in `telemetry.Setup` reads the same `os.Getenv` rather than an injected lookup; a test
  sets them with `t.Setenv`. The SDK's batcher and periodic reader read `OTEL_BSP_SCHEDULE_DELAY` and
  `OTEL_METRIC_EXPORT_INTERVAL`, which the conformance collector shortens.
- **`contrib/exporters/autoexport` is not used.** It selects exporters from `OTEL_*_EXPORTER`, but
  pulls in the gRPC, Prometheus and log exporters (checked 2026-11-01 at v0.72.0), which the static
  image would carry for nothing. The build ships OTLP/HTTP only and refuses other values at startup.
- **A log line joins its trace only through the context.** `internal/logging` reads the span from the
  record's context, so a call must be `InfoContext(ctx, ...)`; a plain `Info` carries no `trace_id`.

## JSON

- **`encoding/json` decodes every number into `float64` by default**, which corrupts an integer past
  2^53, such as a large JSON-RPC id. The output guard decodes the agent's reply with
  `Decoder.UseNumber()`, and the request id is echoed as `json.RawMessage`, so neither is reparsed.
- **`json.Marshal` escapes `<`, `>` and `&` as `<` and friends.** That is valid JSON but
  changes text the agent wrote, so the output guard re-encodes with `Encoder.SetEscapeHTML(false)`.
  It also re-sorts object keys, which is why a reply the guard leaves alone is returned unchanged
  rather than re-encoded.

## Regular expressions (porting proxy.py's patterns)

- **RE2 has no lookbehind or lookahead.** `proxy.py`'s email pattern opens with `(?<![\w.+-])`, which
  only keeps Python's backtracking linear; RE2 is linear anyway, and a leftmost match starts at the
  start of an address run either way, so `internal/feed` drops it. The street-address pattern's
  stopword lookahead does change what matches, so `internal/feed` writes that pattern out by hand
  (`addressAt`). Checked 2026-10-31 against `proxy.moderate()` on the cases in `feed_test.go`.
- **`\w`, `\d`, `\s` and `\b` are ASCII in RE2 and Unicode in Python 3.** Where a pattern meets
  personal data the feed uses Unicode classes (`\p{L}\p{N}_`, `\p{Nd}`), so "josé@example.com" is
  still masked. The topic phrases keep RE2's ASCII `\b`, which the README lists as a difference. The
  code-of-conduct terms (`guard.Conduct`) need no `\b`: the text is folded first and `[a-z0-9]` is the
  word edge, the left one checked by hand and the right one consumed after the capture group, which
  leftmost-first matching resolves as Python's lookahead does. Python's `\s` (`str.isspace`) is written
  out as `[\pZ\t\n\v\f\r\x{1c}-\x{1f}\x{85}]` there.
- **A Python string slice counts characters; a Go string slice counts bytes.** The feed's 280-character
  cut slices `[]rune`.
- **Go's `$` without `(?m)` matches only at the very end; Python's also matches before a final
  newline.** The scratchpad pattern's unclosed-tag branch reaches a trailing newline in Go and stops
  before it in Python. Both strip the result, so the answers agree.

## The spend store (bbolt)

- **`go.etcd.io/bbolt`, not `github.com/boltdb/bolt`.** The original is archived; etcd's fork is the
  maintained one. v1.5.0 (2026-06-03) was latest on proxy.golang.org on 2026-11-01.
- **`bolt.Open` waits forever for the file lock unless `Options.Timeout` is set.** A second process on
  the same file, such as a rolling update's new pod beside the old one, would hang at start instead of
  failing. `spend.OpenStore` sets 2 s and reports `held by another process` (`bolt.ErrTimeout`).
- **A bbolt key is at most 32 KiB and must not be empty.** Session ids come from the browser, so they
  are hashed before use as keys.
- **Durability comes from the commit's fsync.** Leave `NoSync` off; with it on, a crash loses the last
  replies' spend, which is the restart bypass the store exists to close.

## Bedrock over signed HTTP (budget-hop)

`budget-hop` calls Bedrock with plain signed requests, not the SDK's typed operations, so a Converse
request reaches the model with every field the caller wrote. Checked live in us-west-2 on 2026-12-14.

- **The SigV4 signing name is `bedrock`** for the runtime (`bedrock-runtime.<region>.amazonaws.com`) and
  for the control plane (`bedrock.<region>.amazonaws.com`) alike.
- **Percent-encode the model id as one path segment**, `:` and an ARN's `/` included, as the SDKs do
  (`escapeLabel`). `url.PathEscape` leaves `:` alone. `v4.Signer.SignHTTP` escapes the path it is given
  once more for the canonical request, so sign the request exactly as it will be sent.
- **CountTokens is `POST /model/{base id}/count-tokens`** with `{"input": {"converse": {...}}}` holding the
  Converse request's `messages`, `system`, `toolConfig` and `additionalModelRequestFields`. It takes base
  model ids only: a `us.` profile id or an inference profile ARN is refused, as is every Nova model and
  Claude Opus 4.8 (Unleash_an_Agent_Watch_It_Burn#737, 2026-11-13).
- **An application inference profile's base model comes from `GET /inference-profiles/{arn}`** on the
  control plane: `models[].modelArn`, one foundation-model ARN per region the profile routes to.
- **A ConverseStream reply is `application/vnd.amazon.eventstream`**, decoded with
  `aws/protocol/eventstream`. The usage is in the event whose `:event-type` header is `metadata`, the last
  one. A stream cut short has none.
- **`httptrace.ClientTrace.WroteRequest` tells a request that never left from one that did.** Only the
  second can have been billed.
- **Keep Go files out of `$TMPDIR` when it is inside the checkout.** `go vet ./...` and `go mod tidy` read
  every `.go` file under the module root, ignored by git or not; a downloaded source file there added
  its imports to `go.mod`.
