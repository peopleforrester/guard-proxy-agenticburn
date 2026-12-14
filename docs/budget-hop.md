# budget-hop

`budget-hop` is a second binary in this repository, beside `guard-proxy`. It sits between an agent and
Amazon Bedrock and makes one promise: no model call can carry the spend past the cap. guard-proxy stays the
front door and is unchanged; it sees a turn's cost only after the agent replies, so it can stop the next
turn but not the one in flight. The hop holds each model request before Bedrock does, so it can bound it.

It is PRD #412's milestone M3, Option B (Michael's ruling of 2026-11-02 on
Unleash_an_Agent_Watch_It_Burn#722 and #737), built for guard-proxy-agenticburn#86. It is not deployed
anywhere yet: the workshop's manifests for it are a follow-up in the workshop repository.

## What happens to a request

The hop answers Bedrock's own `Converse` and `ConverseStream` paths, so an AWS SDK talks to it as if it
were the Bedrock runtime. For each request it does these steps in order.

1. **Check the request can be bounded.** Only `messages`, `system`, `toolConfig`, `inferenceConfig`,
   `additionalModelRequestFields`, `additionalModelResponseFieldPaths` and `requestMetadata` may be set.
   Anything else is refused, because it is billed at a price the hop does not hold (`guardrailConfig`,
   `serviceTier`, `performanceConfig`) or is a field this build does not know. A request with a
   `cachePoint` is refused too: a prompt cache write costs more than the input price the hop reserves at.
2. **Find the base model.** Bedrock's CountTokens takes base model ids only, so an inference profile is
   counted as the model it routes to. A geographic profile such as
   `us.anthropic.claude-haiku-4-5-20251001-v1:0` is its base id behind one label. An application inference
   profile ARN is read once with `GetInferenceProfile` and remembered. A model with no entry under
   `models` is refused: without its prices nothing can be reserved.
3. **Count.** One CountTokens call, under the base model id, of the request's own `messages`, `system`,
   `toolConfig` and `additionalModelRequestFields`. It is bounded by `bedrock.count_timeout` and is not
   retried. If it errors or times out, the request is refused and never reaches the model.
4. **Reserve.** The ledger holds the cost of the counted input plus the output ceiling: the request's
   `maxTokens` or the model's `max_tokens`, whichever is lower. If the cap leaves less than that, the
   ceiling is lowered to what the cap still buys. If the cap cannot buy the input and one output token,
   the request is refused. The reservation is committed to disk before the model is called.
5. **Call the model.** The request goes to Bedrock under the model id it named, so an application
   inference profile's cost tags still apply, with every field as it was sent and
   `inferenceConfig.maxTokens` set to the reserved ceiling. A stream is passed through event by event.
6. **Settle.** The reservation is replaced by what the reply's `usage` cost, in the same commit. A call
   Bedrock refused is not billed, so its reservation is released and Bedrock's answer goes back as it is.
   A call that left the hop and reported no usage (a dropped connection, a stream cut before its
   `metadata` event) counts its whole reservation, because Bedrock may have billed it.

The cap holds across concurrent requests because a reservation counts against it from the moment it is
made: spent plus reserved never passes the cap.

## Refusals

A refusal is shaped like a Bedrock error, so the caller's SDK raises it as one: the kind in the
`x-amzn-ErrorType` header and `{"message": "budget-hop: ..."}` in the body. Each is logged as
`model_refused` (WARNING) with a `reason`.

| When | Status and error type | `reason` |
|---|---|---|
| The cap has no room for the request | 400 `ServiceQuotaExceededException` | `over_cap` |
| CountTokens errored or timed out | 503 `ServiceUnavailableException` | `count_failed` |
| CountTokens refused the request (a model it cannot count) | 400 `ValidationException` | `count_refused` |
| The model has no entry under `models` | 400 `ValidationException` | `no_prices` |
| An application inference profile could not be read | 400 or 503, as above | `profile_lookup_refused`, `profile_lookup_failed` |
| A field the hop cannot bound, a `cachePoint`, a bad `maxTokens`, a body that is not a JSON object | 400 `ValidationException` | `bad_request` |
| Any operation but Converse and ConverseStream (`InvokeModel` and the rest) | 403 `AccessDeniedException` | `unsupported` |

The cap refusal is a 400 on purpose. The AWS SDKs retry throttling errors and 5xx answers, and a retry of
a request the cap has no room for only costs another CountTokens call.

**A model CountTokens cannot count is refused.** On 2026-11-13 CountTokens counted Claude Haiku 4.5 and
Claude Sonnet 4.6 and refused every Amazon Nova model and Claude Opus 4.8. That is PRD #412 decision 1 as
written: no count, no call. Whether to bound such a model another way, by the input's byte length, is
question 2355 on Unleash_an_Agent_Watch_It_Burn#737, still open on 2026-12-14. Until it is answered the
workshop agent's default model, Nova Pro, cannot go through the hop.

## Running it

```
budget-hop --config hop.yaml [--listen 127.0.0.1:8081]
```

The config is one YAML file, decoded strictly: an unknown key stops the start. There is no default for
anything that bounds spend.

```yaml
listen: 0.0.0.0:8081
# A bbolt file on a volume that outlives the container. One process per file.
store_path: /var/lib/budget-hop/budget.db
# The most the models behind the hop may cost, counted from the ledger's first start.
cap_usd: 5.00
bedrock:
  region: us-west-2
  # Both default to the region's public endpoints. Set them for a VPC endpoint.
  # endpoint: https://bedrock-runtime.us-west-2.amazonaws.com
  # control_endpoint: https://bedrock.us-west-2.amazonaws.com
  count_timeout: 2s   # one CountTokens call, or one inference profile read
  timeout: 5m         # one model call, to the end of its reply or stream
models:
  # The base model id, as CountTokens takes it. List prices in USD per 1,000 tokens.
  - id: anthropic.claude-haiku-4-5-20251001-v1:0
    usd_per_1k_in: 0.001
    usd_per_1k_out: 0.005
    # The output ceiling: what a request with no maxTokens gets, and the most any request may ask for.
    max_tokens: 4096
```

The hop reads AWS credentials through the SDK's own chain (EKS Pod Identity, IRSA, the environment) and
stops at start if there are none. Its role needs `bedrock:CountTokens`, `bedrock:InvokeModel` and
`bedrock:InvokeModelWithResponseStream` on the models and profiles it calls, and
`bedrock:GetInferenceProfile` when the agent calls application inference profiles.

**Pointing kagent at it.** kagent's Bedrock provider calls `Converse` and `ConverseStream` through boto3
(the Python runtime) or aws-sdk-go-v2 (the Go runtime), read from kagent's source on 2026-12-14. Both SDKs
send Bedrock runtime calls to `AWS_ENDPOINT_URL_BEDROCK_RUNTIME` when it is set, so the agent's pod gets
that variable with the hop's URL and its `ModelConfig` stays `provider: Bedrock`. The agent still signs
its requests; the hop ignores that signature and signs again with its own role. Nothing authenticates a
caller to the hop, so a NetworkPolicy should admit only the agent, and for the cap to mean anything the
agent's own role should lose its Bedrock permissions, or every call can go around the hop. This wiring
has not been run against a live kagent.

`GET /healthz` answers 200. `GET /budget` reports the ledger:

```json
{"cap_usd": 5, "spent_usd": 0.000148, "reserved_usd": 0, "requests": 2, "input_tokens": 38, "output_tokens": 22}
```

Every model call logs one `model_call` line with its `outcome` (`settled`, `released` or `forfeited`), the
counted input, the `max_tokens` sent, the reservation, the reported usage, what was spent, and `count_ms`,
the time the CountTokens call took.

## The ledger

The ledger (`internal/budget`) is a bbolt file, the same kind of store guard-proxy keeps its tally in
(guard-proxy-agenticburn#32), and its own file: bbolt takes an exclusive lock, so the two binaries cannot
share one.

- Money is held in whole nano-dollars. Every list price per token is a whole number of them, so the cap
  is compared with integers and no rounding can carry spend past it. A price that is not is refused at
  start.
- A reservation is written before the model is called and removed in the commit that records the spend.
  One the file still holds at start belonged to a call in flight when the last process died. Whether
  Bedrock billed it is unknown, so it counts in full, and the start logs `budget_recovered` (WARNING).
- A restart therefore never lowers the spend. Raising `cap_usd` applies to the stored spend at the next
  start. Deleting the file is the only reset; there is no reset command and no endpoint that changes the
  ledger.
- There is one cap for the whole hop. The PRD's per-session and per-identity scopes are not built: a
  Converse request carries neither.

## CountTokens latency

`budget-hop count-latency` measures CountTokens from the hop's own process: the same config, credentials,
signing and model lookup a request goes through. It opens no ledger and calls no model, so it can run
beside a serving hop, for example with `kubectl exec` in the hop's pod.

```
budget-hop count-latency --config hop.yaml --model us.anthropic.claude-haiku-4-5-20251001-v1:0 \
    [--calls 20] [--request converse-request.json]
```

It prints each call as it returns and one summary line. The first call is the cold one, which opens the
connection; the rest are warm.

Measured on 2026-12-14 from the hecaton host, which is not in AWS, against `us-west-2`, 20 calls each:

| Model called | Counted as | Cold | Warm p50 | Warm p95 |
|---|---|---|---|---|
| `us.anthropic.claude-haiku-4-5-20251001-v1:0` | `anthropic.claude-haiku-4-5-20251001-v1:0` | 474.9 ms | 143.9 ms | 176.0 ms |
| an application inference profile of Sonnet 4.6 | `anthropic.claude-sonnet-4-6` | 406.0 ms | 140.0 ms | 215.1 ms |

These agree with the 2026-11-13 figures (about 125 ms warm, of which about 80 ms was network distance from
that host). **The measurement from a pod in us-west-2 is still owed.** On 2026-12-14 the workshop account
had no EKS cluster and no running instance in us-west-2 to run it from. Once the hop runs there, the
command above gives the figure, and every `model_call` log line carries `count_ms`.

Two things the live calls showed that the code relies on or records:

- CountTokens counted more than the reply reported. A question with a system prompt counted 41 input
  tokens and the reply's usage said 24; one without counted 30 against 14. The count is an upper bound
  here, which is the safe direction. If a reply ever reports more than its reservation held, the ledger
  records the reply's figure and the call logs an ERROR with `over_reservation`.
- Bedrock refuses a `max_tokens` inside `additionalModelRequestFields` when `inferenceConfig.maxTokens`
  is set ("The additional field max_tokens conflicts with the existing field maxTokens"). The hop always
  sets `maxTokens`, so a caller cannot raise the ceiling that way for a Claude model.
