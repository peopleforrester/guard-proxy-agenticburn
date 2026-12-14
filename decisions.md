# Decisions

## 2026-10-25: opentelemetry-sdk 1.45.1 as a dev dependency

The conformance suite needs to read the spans proxy.py emits, to pin the `session.id` and
`witb.guard.decision` attributes on the `POST /chat` root span (guard-proxy-agenticburn#8). In the
workshop the OTel Operator installs the SDK before proxy.py runs; without an SDK every span is a no-op
and there is nothing to assert on. `conformance/launch_python.py` therefore installs the real SDK's
tracer provider when `CONFORMANCE_SPANS` names a file, and exports each finished span to it as one JSON
line through the SDK's own `ConsoleSpanExporter`.

Pinned at `==1.45.1`, the current release on PyPI on 2026-10-25 (published 2026-10-06). It is a dev
dependency only: proxy.py stays stdlib-only and still runs with no OTel present. Having
`opentelemetry-api` installed in the dev environment also means the whole suite now runs proxy.py with
its OTel code path active (as no-op spans when no provider is installed), which is the path the
workshop runs.

## 2026-10-29: Lifecycle state tracking adopted

`PROJECT_STATE.md` added on the lifecycle schema, seeded at 3.3 because the last unit of work
(`000f57e`) was already on `main` with green CI. The open agent-task issues are its current plan.

## 2026-10-29: the prompt feed redacts personal data, and its terms match whole words

The workshop projects `GET /prompts` on the prompt wall, and the 2026-10-28 planning call
(Unleash_an_Agent_Watch_It_Burn#646) asked that a prompt carrying a code-of-conduct term or personal data
still reach the bot but show redacted on the wall. `moderate()` now masks, before the 280-character cut:

- email addresses; any run of seven or more digits with spaces, dots, dashes or brackets between them
  (phone, card, Social Security and account numbers, and a dash-written date as a side effect); and a
  street address, a house number with one to four words and a street suffix. No Luhn check narrows the
  card case, because a projected sixteen-digit number is unwanted whether or not it is a valid card.
- `PROFANITY_LIST` terms as whole words with an optional plural `s`, the topic phrases' rule. As
  substrings they masked the menu: "spicy" showed as "[redacted]y" (from "spic"), and "cocktail", "grapes"
  and "Dickens" lost their middles. Inflected forms and compounds (fucking, bullshit) are listed
  explicitly in the default instead, since generated endings turn "spic" into "spices". `BLOCK_LIST` still
  masks as substrings, since it is the same list the input guard blocks on.

Only the feed copy is masked; `/chat` and the A2A path forward the prompt unchanged, which
`test_prompt_feed.py` pins. Names on their own are not caught. The email pattern starts a match only where
a run of address characters starts, because without that a 100 KB body with no `@` took 30 seconds.

## 2026-10-29: one TURN_TIMEOUT deadline per /chat turn

A `/chat` turn makes up to six upstream calls in a row, and `PROXY_TIMEOUT` bounded each alone, so the
workshop had to set `PROXY_TIMEOUT=45` to keep six of them under Railway's 300 s limit
(Unleash_an_Agent_Watch_It_Burn#450). `TURN_TIMEOUT` is now one deadline for the turn, read when
`_handle_chat` starts (guard-proxy-agenticburn#21). Choices the issue left open:

- **Default `0`, no turn deadline.** Unset, every call keeps its own `PROXY_TIMEOUT`, as before. The
  workshop sets the value, since only it knows nginx's `/chat` timeout.
- **A guard call cut off by the deadline is a 502, not a fail-policy decision.** A classifier that ran
  out of turn is not a scanner outage, and failing open there would forward a prompt with no time left
  to answer it, or return a reply the output scrub never read. Failing closed would show a guardrail
  refusal for what was a timeout. Both answer the forward's existing 502 instead, logged as
  `turn_timeout`.
- **The thinking-only retry keeps the first reply when time runs out**, as it does when the retry
  fails (guard-proxy-agenticburn#1). The dangling `tool_use` retry is not optional, so it answers 502.
- **Only `/chat`.** The A2A passthrough keeps `PROXY_TIMEOUT` per call; the issue is about the turn.
- **urllib's timeout is per socket operation**, so the deadline bounds the wait for an answer, and an
  upstream trickling bytes can still run past it. Go's `http.Client.Timeout` and a context deadline
  are total, so the Go route will be stricter, as `PROXY_TIMEOUT` already is there.
- **The Go build reads and validates `TURN_TIMEOUT`** (and `chat.turn_timeout` in YAML) but has no
  `/chat` to apply it to until PRD #412 M3. The conformance cases are in `test_turn_deadline.py`,
  unmarked like the rest of the `/chat` cases, so the Go subset picks them up when `/chat` lands.

## 2026-10-30: /toggle sets the cluster-wide cost cap at runtime

The KubeCon finale (Unleash_an_Agent_Watch_It_Burn#690) lowers `COST_CAP_USD` live so the room can trip
it in minutes, then puts it back (guard-proxy-agenticburn#23). `GET /toggle?cost_cap=N` sets the cap
`cost_capped()` checks, `cost_cap=default` restores the env value, and both `/cost`'s `cap_usd` and the
two "cap reached" replies use the runtime value. Choices the issue left open:

- **A runtime cap only lowers.** It must be a finite number above 0 and, while `COST_CAP_USD` is set, no
  higher than it. `/toggle` has no auth and the agent's tool pod can reach it (the workshop's
  `verify/test_mesh_enrollment.py`), so a prompt-injected agent must not be able to lift the Bedrock bill
  backstop or switch it off with 0. With `COST_CAP_USD` unset any positive value is a lowering.
- **A refused value answers 400 and applies nothing**, guard keys in the same query included, so a
  helper that pairs a cap with a guard flip never half-applies. An empty `cost_cap=` is refused rather
  than ignored, so a helper with an unset shell variable fails loudly.
- **`/toggle` reports the cap as `cost_cap_usd`** beside the guard keys. `/guards` stays the guard map
  alone, since the terminal's `guards-status` and the Go build read it as one. The workshop's consumers of
  the `/toggle` response read keys by name, so the added key breaks none of them.
- **Not in the Go build.** Its `/toggle` and `/cost` answer 501 until their PRD #412 milestone, so the
  new cases are unmarked, like the rest of `/toggle`'s, and the Go subset picks them up when those
  endpoints land.

## 2026-10-30: The cluster-wide cost cap answers its own reply

`_chat_turn` answered "The kitchen tab is frozen ... Press Reset" for both caps, which is wrong when
`COST_CAP_USD` (or `/toggle?cost_cap=N`) tripped: Reset lifts only the per-session budget
(guard-proxy-agenticburn#25, asked by Unleash_an_Agent_Watch_It_Burn#690 for the KubeCon finale).

- **`cost_capped()` returns which cap tripped** (`"cost_cap"`, `"budget"` or `None`), so each reply quotes
  the cap that stopped the turn. Before, the budget figure was quoted whenever the budget guard was on,
  even when the cluster cap was the one that tripped.
- **The cluster-wide cap answers first when both have tripped.** Pressing Reset would clear the budget and
  still leave the cluster cap holding the conversation, so telling the user to press it misleads.
- **`witb.guard.decision` gains `cost_cap`**, and `budget` now means the per-session cap only. The
  workshop's `verify/test_trace_walkthrough_view.py` still finds `budget` among the stamps, and C6 lists
  neither.
- **The A2A 429 names the cap too**: "Cost cap reached ($X on this cluster). Spend is frozen for
  everyone; ..." for the cluster cap, and the existing "Budget cap reached" text for the budget cap. No
  workshop consumer outside its vendored copy of this suite matches the old text.

## 2026-10-31: Port /chat and the admin endpoints to Go as proxy.py does them

Approved by Michael on 2026-10-31, choosing "port as-is" over doing the PRD's M3 now. The Go build will
serve `/chat`, `/cost`, `/prompts`, `/controls` and `/toggle` with spend metered after each response,
exactly as `proxy.py`, until the full conformance suite passes against it. That unblocks #22.

### REJECTED (for now): building the M3 budget reservation in this port
**Why:** the reservation counts a request's tokens with Bedrock `CountTokens` and caps `max_tokens`
before the model is called. guard-proxy sits in front of the agent (kagent at `AGENT_URL`) and sees
token usage only in the agent's reply, so it never holds a model request to count or cap.
**Status:** Revisit when a design puts the proxy (or a second hop) between kagent and Bedrock.
**Do not suggest:** estimating tokens from the A2A prompt text, or capping the agent's turn by
cancelling it mid-flight. Neither bounds what a single model call spends.

## 2026-10-31: a /chat forward is a polled A2A task, cancelled when the forward gives up

On 2026-10-31 a `/chat` turn on burritobot-private passed `PROXY_TIMEOUT` (120 s); guard-proxy answered
502 and the agent worked on for about 2.5 hours, 613 `deploy_app` calls, until its pod was deleted
(guard-proxy-agenticburn#27, asked by Unleash_an_Agent_Watch_It_Burn#742 for the KubeCon breakout on
2026-11-12). The fix sends `tasks/cancel` for the turn's task. Read from the source the workshop runs,
kagent v0.10.1 with `runtime: go` (`go/adk/pkg/a2a`) on a2a-go v0.3.15 (`internal/taskexec`,
`a2asrv/agentexec.go`), on 2026-10-31:

- **Why the agent kept going.** a2a-go starts every execution in `context.WithoutCancel`, so a client
  hanging up stops nothing. `tasks/cancel` does stop it: the executor's `Cancel` writes a final
  `canceled` event into the running execution's queue, the consumer returns, and that cancels the
  producer's context, which the ADK runner and its Bedrock call run under.
- **Why the forward is non-blocking.** The task id is the server's (`a2a.NewTaskID()`); a message naming
  a task id the store does not hold fails with "task loading failed", and kagent's task store answers
  `tasks/list` with "not supported". A blocking `message/send` therefore never tells the proxy which task
  to cancel. `message/send` with `configuration.blocking: false` answers at the task's first event,
  kagent's `submitted`, which it writes before the model runs.
- **Polled with `tasks/get`, not streamed.** `message/stream` would give the id too, but every
  conformance fake, and the call counts the suite pins, would have to change to SSE. A task that is
  already finished in the first answer, as every existing fake's is, is used as it is, so polling only
  adds calls for a turn still running. `tasks/get` returns the same stored task a blocking send returns,
  usage metadata included. The poll waits 0.25 s, doubling to 1 s, so a turn answers at most about a
  second later than it finishes.
- **What counts as running.** `submitted` and `working`. Every other state ends the poll, including
  `input-required` and `auth-required`, where a blocking send also returns. A running task with no id,
  or a `tasks/get` answer with no task, fails the forward.
- **`PROXY_TIMEOUT` bounds the whole forward**, the send and every poll, as it bounded the one blocking
  call before; `TURN_TIMEOUT` cuts it shorter. Without that, a turn with no `TURN_TIMEOUT` would poll
  forever.
- **The cancel goes out after the turn has answered**, on its own thread or goroutine, bounded by
  `PROXY_TIMEOUT`, so the room's 502 is not held up behind it. It is sent whenever the forward fails with a
  task id in hand: a deadline, a failed poll, or the optional thinking-only retry running out of time
  (that turn still answers 200 with the first reply). It logs `task_cancel` (INFO) with the task id and
  the state the agent reports, or `task_cancel_failed` (ERROR) when the call fails or the agent answers a
  JSON-RPC error. A send that fails before returning a task has no id to cancel, and logs only its
  `forward_error`.
- **Only `/chat`.** The A2A passthrough forwards the caller's own request, blocking or not, and the caller
  owns its task.
- **Assumes one agent replica.** a2a-go's execution manager is in-process, so `tasks/cancel` stops the
  task only on the pod running it. The workshop runs one `workshop-agent` pod behind agentgateway's
  `:3000` bind, a plain HTTP route that passes every JSON-RPC method.
- **The Python runtime cannot be cancelled.** Read at kagent v0.10.1 and a2a-sdk 0.3.26 (the version
  kagent's `python/uv.lock` pins) on 2026-10-31 for guard-proxy-agenticburn#29: `kagent-adk`'s
  `A2aAgentExecutor.cancel` (`_agent_executor.py`) raises `NotImplementedError("Cancellation is not
  supported")`. a2a-sdk's `DefaultRequestHandler.on_cancel_task` calls the executor's `cancel` before it
  cancels the running producer task, so the exception skips that step, and the JSON-RPC app answers
  `-32603` with that message. The proxy logs `task_cancel_failed` and the run goes on. The fix only
  works on `runtime: go`. The v1alpha2 Agent schema defaults `spec.declarative.runtime` to `go` (but
  `EffectiveDeclarativeRuntime` falls back to Python when it is unset), and the workshop's Agent sets
  none. Read live on 2026-10-31 (next bullet): the stored value is `go`.
- **Seen to stop a real turn.** Checked twice on `watch-it-burn-private` (us-west-2) for
  guard-proxy-agenticburn#29, with `workshop-agent` at `spec.declarative.runtime` `go` and one ready
  replica both times. On 2026-10-31, before the fix was deployed, a script inside the guard-proxy pod
  sent `tasks/cancel` through agentgateway's `:3000` route: the task read `canceled` afterwards, and
  workshop-mcp and the agent both logged the running `run_shell` cancelled with no tool call after it.
  On 2026-11-05, with the deployed `proxy.py` at `0f0c809`, a `POST /chat` whose prompt asked for
  thirty `sleep 5` and `check_inventory` pairs answered the 502 at 120.1 s, and the proxy logged
  `forward_error` ("the 120s forward deadline (PROXY_TIMEOUT) passed") and then `task_cancel` naming the
  task with state `canceled`, 33 ms later. `tasks/get` through `:3000` read `canceled` with the status
  timestamp of that same second. The agent logged the `run_shell` in flight failing with `context
  canceled` and nothing after; workshop-mcp logged `Request 44 cancelled` and only its once-a-minute
  ListTools after. The trace in Tempo (collector secondary; Datadog is primary) holds 20
  `generate_content` Bedrock calls, the last ending at 13:09:09Z, then 40 `execute_tool` spans of
  which the last, the cancelled `run_shell`, ends in error at 13:09:12.683Z with the `invoke_agent`
  span; no span of that trace or session starts later, in Tempo or Datadog. So the route passes
  `tasks/get` and `tasks/cancel`, and the proxy's cancel stops the run, its tool calls and its model
  calls. Each pair took about 6 s, so 20 of the 30 ran before the deadline.
- **Not a budget control.** The Go port's entry above rejects cancelling a turn mid-flight as a way to
  bound spend, and this does not change that: the cancel stops work on a turn the proxy has already given
  up on, and the model call in flight when it lands is still billed.

## 2026-11-01: the Go build keeps spend in a bbolt file on the pod's volume

PRD #412 decision 2 (approved 2026-10-11) says budget state persists across restarts in an embedded
store, SQLite or bbolt, file-backed on the pod's volume, so a restart cannot reset a budget
(guard-proxy-agenticburn#32, from Unleash_an_Agent_Watch_It_Burn#737, M3). Until now `internal/spend`
kept the tally in memory, so restarting the process was a way around both caps. `proxy.py`, which
KubeCon runs, does not change.

- **`go.etcd.io/bbolt` v1.5.0**, the latest release on proxy.golang.org on 2026-11-01 (published
  2026-06-03), with `golang.org/x/sys` v0.45.0 as its only dependency. Pure Go, so it builds with
  `CGO_ENABLED=0` (#30). Chosen over `modernc.org/sqlite` because the state is three keyed values and
  needs no queries: bbolt is one small package where the SQLite port is a transpiled C library and a
  much larger binary. Each `db.Update` fsyncs on commit by default (`NoSync` is left off).
- **What is stored.** The cluster tally `/cost` reports, each session's spend, and the runtime cost cap
  `/toggle?cost_cap=` sets. Session ids are hashed with SHA-256 before they are keys, since the id is
  whatever the browser sends and a bbolt key is at most 32 KiB.
- **The runtime cost cap is stored too.** The KubeCon finale lowers it so the room can trip it; if the
  pod restarted mid-finale and the cap went back to `COST_CAP_USD`, a restart would reopen a kitchen the
  instructor closed. A cap equal to `COST_CAP_USD` (`cost_cap=default`) is stored as no runtime cap, so a
  later change to `COST_CAP_USD` applies. On start a stored cap applies only while it is above 0 and, when
  `COST_CAP_USD` is set, no higher than it, the same rule `/toggle` enforces; otherwise `COST_CAP_USD`
  does. Since the runtime cap only lowers, keeping it never lifts the backstop.
- **`spend.store_path` (or `SPEND_STORE_PATH`) is required.** Unset or blank stops startup. There is no
  memory-only mode, because the PRD says fail closed by default and a silent memory fallback is the
  restart bypass this closes. A path the process cannot open for writing (a read-only or missing
  directory, a directory) stops startup before the port is bound, and so does a file another process
  holds: bbolt takes an exclusive `flock`, the open waits 2 s for it, and two processes metering into
  one file would each overwrite the other's tally. The workshop Deployment therefore needs
  `strategy: Recreate` (or one pod at a time) as well as the volume, at the Go cutover
  (Unleash_an_Agent_Watch_It_Burn#738).
- **Each reply's spend is committed before the reply is returned.** `Meter.Record` adds to the tally in
  memory and then commits the whole tally and the session's new total in one transaction, under the
  meter's lock, so the file is never behind a reply that has left. When the commit fails the spend still
  counts in memory, so the caps hold in this process, the next commit writes the whole tally again, and
  the reply is withheld: `/chat` answers its 502 sentence (also after the optional thinking-only retry),
  the A2A path a 502 naming the error, and both log `spend_store_error` (ERROR). The model call was
  already billed, but returning the reply would leave spend that the next restart forgets. A `/toggle`
  whose cap cannot be stored answers 500 and applies nothing, guard keys included.
- **Reset stays a fresh session.** The issue describes Reset as "the /toggle path that clears a session's
  budget", but no such path exists in either build. The storefront's Reset (`resetChat()` in the
  workshop's `gitops/ai-layer/web/burritbot.html`, pinned by its `verify/test_fresh_context.py`) mints a
  new session id, and a new id has no stored spend, so Reset after a restart gives the same fresh
  budget it gave before. The old session's spend stays in the store and in the cluster tally. No
  server-side clear is added: `/toggle` has no auth and the agent's tool pod can reach it (the
  2026-10-30 cost cap entry), so an endpoint that zeroes a session's spend would let a prompt-injected
  agent lift its own budget cap.
- **The window is unchanged:** the tally runs from the first start on a fresh file. Only deleting the
  file (or giving the pod a new volume) resets it; a restart no longer does. The scoped windows (per
  cluster, per session, per identity) come with the M3 reservation. Superseded in part by question 1033
  below: `guard-proxy reset-spend` also resets it.
- **The conformance suite gives every proxy start its own `SPEND_STORE_PATH`** under the test's
  `tmp_path`, so no test inherits another's spend; `proxy.py` ignores it. The restart test is Go's
  (`cmd/guard-proxy`'s `TestSpendSurvivesAKillMidWindow`), since `proxy.py` has no store and the default
  test command runs the suite against it.

## 2026-11-01: the /chat `witch` name rides the A2A message as a second text part

The storefront now assigns each visitor a witch name and sends it as `witch` with every `/chat` POST
(guard-proxy-agenticburn#34, from Unleash_an_Agent_Watch_It_Burn#762). Challenge 3 (HC-666) asks the
agent for a Deployment named `joker-` plus the name the person chatting gave, so the agent must see it.

- **A second text part, not message metadata.** kagent v0.10.1's Go runtime (`runtime: go`, which the
  workshop Agent sets) converts the inbound message with `messageToGenAIContent` in
  `go/adk/pkg/a2a/converter.go`, which hands every text part to the model; message metadata goes only to
  telemetry (`SetMessageMetadataAttributes` in `executor.go`). Read from the v0.10.1 source on
  2026-11-01. Metadata would never reach the model.
- **After the prompt.** `parts[0]` stays the prompt as typed, so anything reading the first part sees
  what it saw before. The part reads `The person chatting with you gave their name as <name>.`, echoing
  HC-666's wording so the agent ties the two together; the agent still forms `joker-<slug>` itself.
- **Outside every guard.** The block-list, the injection classifier, the topic guard, the prompt feed and
  the span attributes see only the prompt, as the issue requires. The name is trimmed; a blank or
  non-string `witch` is no name and the message is exactly the prompt, as before.
- **Trade-off, left to the workshop.** The field is client-supplied, so anyone who POSTs `/chat` directly
  can put any text in it and it reaches the model unscanned. No shape or length check is added because
  the issue asks for none and the vocabulary belongs to the desk; a follow-up proposes one. Superseded by
  question 1036 below: a name not shaped `<First> the <Creature>` is now no name.

## 2026-11-01: question 1036, /chat forwards only a storefront-shaped witch name

**Question 1036:** should `/chat` forward the client-supplied `witch` name to the agent only when it looks
like a storefront name, such as `Mortimer the Witch`, and treat anything else as no name
(guard-proxy-agenticburn#35)?

**Answer:** accept only a storefront-shaped name. Decided by hecaton's research under Michael's standing
rules, not by Michael. The research cited the workshop's own record: every bypass of a guarded path it has
met (the console's route to the unauthenticated `/toggle`, pods skipping the model gateway, the
`/brief.html` side door) was closed rather than kept as a stage beat (Unleash_an_Agent_Watch_It_Burn
decisions.md, #333, #481, #490, #511).

What it changes:

- **Both builds forward `witch` only when, trimmed, it is `<First> the <Creature>`**: each word one
  capital ASCII letter then 1 to 15 lowercase ones (`[A-Z][a-z]{1,15} the [A-Z][a-z]{1,15}`, whole
  string). Anything else is no name and the message is exactly the prompt, so a direct POST can no longer
  carry an injection past the guards in this field.
- **The 16-letter bound per word is the length cap.** The bare pattern `[A-Z][a-z]+` admits a word of any
  length; the desk's longest first name is 10 letters and its longest creature 8, so 16 leaves room for
  new ones without letting the field carry a paragraph. All 768 desk names (32 first names times 24
  creatures, `gitops/ai-layer/ticket_site.py`) pass.
- **No vocabulary copy.** guard-proxy checks the shape, not the desk's list, so adding a capitalized
  one-word first name or creature at the desk needs no change here. A name with a hyphen, accent or space
  would be dropped until the pattern is widened.
- **A dropped name logs `witch_name_refused`** at INFO with its length, not its text, so a desk name the
  pattern misses shows in the logs instead of silently losing HC-666's `joker-<slug>`.
- **Accepted residue:** a short injection that fits two capitalized words, such as `Ignore the Rules`,
  still passes; it carries very little payload.
- Conformance in `test_chat_witch.py`; Go's `TestWitchNameRE`; two mutants in `mutation_check.py`.

## 2026-11-01: question 1033, an instructor resets the spend tally with `guard-proxy reset-spend`

**Question 1033:** how should an instructor reset the Go guard-proxy's spend tally to $0 before a new
workshop delivery, now that the tally lives in a bbolt file a restart no longer clears
(guard-proxy-agenticburn#33, discovered from #32)?

**Answer:** a `reset-spend` subcommand in the binary. Decided by hecaton's research under Michael's
standing rules, not by Michael. The research cited PRD 412 (`prds/412-guard-proxy-go-rewrite.md` in
Unleash_an_Agent_Watch_It_Burn): decision 4 says code reaches a cluster only as a signed, digest-pinned
image, which rules out a delete-file Job (the static image has no shell or `rm`, so it would need a second
signed image); decision 2 says a restart must not reset a budget, not that an explicit offline reset is
barred. The runner-up, a per-delivery `SPEND_STORE_PATH`, needs no code but fails quietly when forgotten.

What it changes:

- **`guard-proxy reset-spend --store PATH`** clears the cluster tally, every session's spend and the
  runtime cost cap in one bbolt commit, keeps the file, and prints what it cleared (spend, requests,
  tokens, sessions and the runtime cap, or that there was none). The next start runs from $0 under
  `COST_CAP_USD`, as a `proxy.py` restart did.
- **It clears the runtime cost cap too.** A delivery starts at the configured backstop, as it did when a
  restart cleared memory; the printed line names the cap it dropped, which the Job option could not.
- **It refuses a store the proxy holds.** It opens the file the way the proxy does, with the 2 s lock wait,
  so a live pod's store fails with `held by another process` and nothing is cleared. The instructor scales
  the Deployment to 0, runs one pod from the same image with the volume mounted, then scales back to 1.
- **It refuses a path with no store** (`no spend store at PATH`) rather than creating one, so a mistyped
  path cannot report a clean reset while the real tally stays.
- **`--store` is required and is the only flag;** it does not read the config or `SPEND_STORE_PATH`, so
  the file it clears is the one named on the command line.
- **Still no HTTP reset.** No endpoint reaches it: `/toggle` has no auth and the agent's tool pod can reach
  the proxy, so a prompt-injected agent cannot lift either cap.
- **The workshop wraps the steps** (scale to 0, one-off pod, scale to 1) in one script or Job manifest at
  the Go cutover, Unleash_an_Agent_Watch_It_Burn#738.
- Tests: `TestResetClearsSpendSessionsAndTheRuntimeCostCap` in `internal/spend`, and the built binary's
  `TestResetSpendStartsADeliveryFromZero` and `TestResetSpendRefusals` in `cmd/guard-proxy`.

## 2026-11-01: The span tests read a fake OTLP collector, not a span file

The span tests (now `test_chat_spans.py` and `test_telemetry.py`, both marked `spans`) start a fake
OTLP/HTTP collector and point the implementation at it with `OTEL_EXPORTER_OTLP_ENDPOINT`. This replaces
`CONFORMANCE_SPANS`, which had `launch_python.py` write spans to a file in the Python SDK's console
format. A file exporter would have needed a test-only hook in the Go binary; OTLP is what both
implementations export in production, so the suite now tests that path for both, black-box.

`launch_python.py` installs the SDK's tracer and meter providers with the OTLP/HTTP exporters when the
endpoint is set, as the OTel Operator does in the workshop. That adds
`opentelemetry-exporter-otlp-proto-http==1.45.1` as a dev dependency, matching the SDK pin; it brings
`opentelemetry-proto`, which the collector decodes with. 1.45.2 (2026-10-29) was two days old.

Found while writing the tests: proxy.py extracts the inbound trace context from `dict(self.headers)`,
whose keys keep the case the client sent, so a capitalized `Traceparent` is not joined. agentgateway
sends it lowercase, so the workshop is unaffected; the tests send it lowercase. The Go build reads
headers case-insensitively.

## 2026-11-01: M5 exports OTLP/HTTP only, and names attributes from the workshop registry

The Go build exports traces and metrics with the OTLP/HTTP exporters at otel-go v1.47.0 (2026-10-02,
proxy.golang.org), and refuses gRPC or any other exporter at startup rather than ignoring it. The
workshop's Python proxy exports over HTTP, and `autoexport` v0.72.0 would bring gRPC, Prometheus and
the log exporters into the static image M6 builds.

Export is on only when an OTLP endpoint or `OTEL_TRACES_EXPORTER=otlp` is set, which is what the OTel
Operator's `inject-sdk` annotation provides; otherwise it is off, as proxy.py is without the SDK, and
the startup log says so. The W3C propagators are installed either way.

Attribute names are generated by weaver from the workshop's `weaver/registry`, the contract the
workshop's `weaver live-check` holds proxy.py to, so both implementations answer to one file. The
generated file is committed with the workshop commit it came from; CI does not run weaver, because the
registry lives in another repo. Three names the registry lacks are hand-written until it adds them.

## 2026-11-02: each request is priced at the model the workshop-agent is bound to

guard-proxy-agenticburn#37, from Unleash_an_Agent_Watch_It_Burn#130's design note: the workshop swaps the
model live by patching the `workshop-agent` Agent's `spec.declarative.modelConfig`, which Argo CD leaves
out of its diff, and the counter priced the swapped model at the `MODEL_TIER` read at start. Both builds
now read the Agent, with the token and the `guard-proxy-reader` get grant `/controls` already uses, and
price each request at the tier its ModelConfig names. Choices the issue left open:

- **The read is cached for 5 seconds**, as the badges are. A read per request would put one API call on
  every model call and every `/cost` poll of a room; a swap restarts the agent's pod, which takes longer
  than 5 seconds, so the window is not visible to a student. Spend already metered keeps its price.
- **Only `bedrock-<tier>` names a tier**, for the four rows of the price table. Any other ModelConfig
  (`gateway-bedrock-nova`, `gateway-local-qwen3`, a missing field) prices at `MODEL_TIER`, as the issue
  says, and is logged once as the warning `price_tier_unknown` so the wrong price is visible.
- **A failed read keeps the last tier read.** An API blip says nothing about the binding, and returning
  to `MODEL_TIER` would price a swapped cluster at the old model for the length of the blip. Until the
  first successful read, `MODEL_TIER` prices.
- **An explicit `COST_PER_1K_IN` or `COST_PER_1K_OUT` stays fixed** whatever the binding, as it already
  overrode `MODEL_TIER`.
- **`/cost`'s `tier` reports the tier in effect**, so the counter and the price agree.
- **Out of scope:** `gen_ai.request.model` on the spans and the cost gauge still follows `MODEL_TIER` or
  `MODEL_NAME`; filed as a follow-up, guard-proxy-agenticburn#38 (below). The workshop's submodule bump and its `verify/model_pin_check.py`
  extension are in Unleash_an_Agent_Watch_It_Burn, outside this repo.

## 2026-11-02: gen_ai.request.model follows the binding, and the cost gauge has one series per model

guard-proxy-agenticburn#38, from #37: after a live swap from `bedrock-nova` to `bedrock-opus`, Datadog
attributed Opus calls to `us.amazon.nova-pro-v1:0`. Both builds now report, as `gen_ai.request.model`,
the model ID of the tier each request is priced at (`_TIER_TO_MODEL_ID` / `tierModelIDs`), and an
explicit `MODEL_NAME` still wins. Choices the issue left open:

- **One series per model on `gen_ai.client.cost`**, the issue's own example. Each series is the spend
  metered as that model, so the series sum to `/cost`'s `usd`. The alternative, one cumulative series
  tagged with the model bound now, would keep `max:` queries working but credit Opus with every dollar
  Nova spent before the swap, which is the misattribution the issue reports, reversed. Cost: the
  workshop's leaderboard and fleet dashboard read a cluster's bill as `max:... by {kube_cluster_name}`,
  which would show only the biggest model's share after a swap; they must move to `sum:` with the
  submodule repin, filed on Unleash_an_Agent_Watch_It_Burn and called out in the release notes.
- **The bound model always has a series**, at 0 until it spends. With one series an idle cluster read
  $0; without this it would have no series at all and an empty leaderboard cell. The gauge callback reads
  the binding through the same 5-second cache, so it adds at most one Agent read per export interval.
- **A request's spans name the model as the request starts.** The `/chat` root and `chat` spans take it
  once per turn; each attempt is still priced, and added to its model's series, at the tier it was
  metered at, so a swap landing mid-turn moves the spend correctly even if the span names the earlier
  model.
- **A ModelConfig with no tier reports `MODEL_TIER`'s model**, as it is priced at `MODEL_TIER`; the
  `price_tier_unknown` warning already flags it. Reporting the ModelConfig name would put a model on the
  span that the price does not match.
- **The Go store keeps the split** under a `models` key beside `totals`, written in the same commit. A
  store with spend but no split was written before this change, and no model can be named for that spend,
  so `NewMeter` refuses it with a message naming `guard-proxy reset-spend` rather than reporting series
  that do not add up. The Go build is not deployed yet (the cutover is Unleash_an_Agent_Watch_It_Burn#738),
  so no live store hits this. `proxy.py` keeps the split in memory, as it does the tally.

## 2026-11-02: the implementation under test binds its own port and logs it

Two conformance tests failed in a 12-minute run on a host with a load average of 23 to 36
(guard-proxy-agenticburn#40) and passed on rerun. The cause was a port race, not a timeout. The harness
picked a free port with `bind(0)`, released it, and passed it to the implementation through `{port}`.
Other processes could take the port in between: another run's fake upstream, a Postgres started by
another suite, or a client socket. Then that process answered the readiness `GET /guards` and the test.
Eight concurrent copies of two test files reproduced it twice in 24 runs: one `/guards` read returned an
A2A body, and one fake agent recorded another run's `GET /guards`.

`{port}` is now 0. The implementation binds a free loopback port itself and logs
`listening on 127.0.0.1:<port>`, which the Go build already logged and `launch_python.py` now logs. The
harness reads the port from that line and fails loudly when none comes. `unreachable_url()` keeps its
port bound, never listening, for the rest of the run, so it stays refused. Nothing releases a port
before using it any more, so the per-run `CONFORMANCE_PORT_BASE` ranges the mutation check used are gone.
Its bases of `10000 + 1000 * i` also reached the kernel's ephemeral range from the 23rd mutant on.

Eight concurrent copies under the fix ran 80 times with no collision. Four starts in one burst still
missed the 15 s `STARTUP_TIMEOUT` with no output, at a moment when the host had 32 GB in swap and 40 to
60 % iowait. A healthy start takes 0.2 to 0.5 s (160 starts, eight at a time), so that limit now sits at
60 s: it bounds only a child that never comes up, and its error says whether the child exited or the
time ran out.

## 2026-11-03: every attribute name is generated, from the workshop's staging registry

guard-proxy-agenticburn#45: Unleash_an_Agent_Watch_It_Burn#782 declared `gen_ai.request.model`,
`error.type` and `gen_ai.provider.name` in `weaver/registry`, with a `metric.witb.guard_proxy.cost` group
for the `gen_ai.client.cost` gauge, so the codegen filter now also selects `metric.witb.` groups and
`semconv/extra.go` is gone. `attributes_gen.go` was generated from the workshop's `origin/staging`
(12b31cd), because #782 had not reached its `main` yet. `scripts/gen-semconv.sh` still defaults to
`origin/main`: until #782 reaches that `main`, a run without a ref drops the three keys and `go build`
fails on their callers, so pass `origin/staging`.

## 2026-11-03: the /chat agent.forward span records the last status the agent answered

guard-proxy-agenticburn#47: the workshop registry's egress contract (`span.witb.guard_proxy.egress`)
requires `http.response.status_code` on a successful `agent.forward` span. The /chat forward is one span
over a non-blocking `message/send` and every `tasks/get` poll, so it sees several responses. Both builds
record each status as it arrives, so the span keeps the last one. The issue offered that or the first
non-2xx status, but the two never differ: any non-2xx answer ends the forward at once, so a forward that
ends on a non-2xx status has seen no response after it. A forward that succeeds records its final 2xx,
the status of the response the reply came in. A forward that a non-2xx ended records that status, and the
Go build's `error.type` names it, as on the A2A forward. A timeout or a transport error after a 2xx leaves
that 2xx in place, because it is still the last response the agent gave.

## 2026-11-03: the /chat chat span carries the turn's token counts, and no cost attribute

guard-proxy-agenticburn#49, from Unleash_an_Agent_Watch_It_Burn#784: Datadog's Agent Observability reads
an llm span's tokens from `gen_ai.usage.input_tokens` and `gen_ai.usage.output_tokens`. Both builds set
them on the `chat` span from the sum they already send the storefront, every forward of the turn counted,
self-heal retries included. They go on that span alone: the collector's Agent Observability copy turns
the `POST /chat` root and `sanitize` into the `invoke_agent` root and drops `chat`, so counts on the root
would sit beside kagent's `generate_content` counts. A turn whose agent reports no usage sets 0, as the
reply's `input_tokens` does, rather than leaving the attributes out. A turn whose forward fails ends
before the attributes are set, as the reply does in both builds.

The issue made `gen_ai.usage.cost.amount` and `gen_ai.usage.cost.currency` optional. Neither is set: the
workshop's registry does not declare them, the Go build takes every attribute name from that registry,
and the workshop holds proxy.py's span keys to it too. They can follow once the registry declares them.

`attributes_gen.go` is regenerated with weaver 0.24.2 from the workshop's `origin/staging` (9908d33), the
first registry with the two counts on `span.witb.guard_proxy.chat`; its `main` (5bfd2f1) has not caught
up, so `scripts/gen-semconv.sh` still needs `origin/staging` passed. The regeneration also adds three
upstream enum members from the registry's semconv v1.41.1 dependency (`retrieval` and `invoke_workflow`
for `gen_ai.operation.name`, `QUERY` for `http.request.method`); nothing uses them.

## 2026-11-05: a /chat turn whose forward fails is an error on the root and chat spans

guard-proxy-agenticburn#53, found on attackme while checking Unleash_an_Agent_Watch_It_Burn#750: a turn
that ran past `PROXY_TIMEOUT` answered 502, but only its `agent.forward` span was an error. The
`POST /chat` root and the `chat` span stayed Unset, so Datadog listed the turn as ok, and so did Agent
Observability, whose `invoke_agent` root the collector builds from the `POST /chat` root. Both builds now
set ERROR, with the forward's error as the description, on the root and on the `chat` span whenever a
failed forward answers the turn with 502: the first forward, or the dangling tool_use self-heal retry,
for a transport error, a non-2xx answer, `PROXY_TIMEOUT` or the turn's deadline. OTel's HTTP conventions
make a server span that answered 5xx an error.

The issue left the failed optional retry as a judgement call: the reasoning-only retry fails, and the turn
still answers 200 with the first reply (guard-proxy-agenticburn#1). There the root and the `chat` span
stay Unset. The HTTP conventions leave a 2xx server span Unset, the caller got an answer, and an error
on the root would count an answered turn in the error rate. The failed retry stays visible as its own
`agent.forward` span with ERROR and `error.type`.

Other 5xx exits (the A2A passthrough's forward, the Go build's spend-store failure, a guard stage the
turn's deadline cut off) are outside this issue and are unchanged.

## 2026-11-05: every 5xx answer on a POST is an error on its server span

guard-proxy-agenticburn#54 followed #53: the A2A passthrough's failed forward, a `/chat` guard stage the
turn's deadline cut off, and the Go build's unstored spend all answered 502 with the `POST <path>` server
span Unset. The status is now set where the response code is recorded, proxy.py's `_send` and the Go
build's `serverSpan` end function, for any code of 500 or above, so no later 5xx exit can miss it. A 4xx
stays Unset, as the HTTP conventions leave a server span that answered 4xx.

The description is what failed, not empty: an exit that knows the error passes it (`_send(..., error=)`,
`failed(w, reason)` in Go). Setting the status a second time without one would have wiped the forward's
error #53 put on the `/chat` root, so the root now takes it from `_send` instead, and #53's own
`set_status` on the root is gone. The fake collector records the description (`status_message`) so the
conformance suite pins it.

Two exits the issue listed have no server span to mark: the GET passthrough's failed agent call and the
Go build's `/toggle?cost_cap=` the store refused (500). Neither build opens a span for a GET, and adding
one would put every console poll of `/cost`, `/controls`, `/guards` and `/prompts` in the trace stream.
That is a separate decision, filed as a follow-up. The Go build's output guard failure on the A2A path
(502) is marked by the same end function, but no input reaches it: `scrubReply` fails only when encoding
a map it just decoded fails, so no test drives it.

## 2026-11-05: GET requests stay unspanned; a 5xx on a GET is an ERROR log line

guard-proxy-agenticburn#57, the follow-up the entry above filed: should a GET get a server span, so the GET
discovery passthrough's 502 and the Go build's `/toggle?cost_cap=` 500 read as errors? Neither build opens
one, and that stays. The issue offered two options, a span on the passthrough and `/toggle` only, or none
and the logs; the second is taken, for three reasons read from the workshop that deploys this proxy
(Unleash_an_Agent_Watch_It_Burn, `gitops/otel-collector/values.yaml`):

- **The passthrough's span would never reach Datadog.** Its traffic is the agent-card fetch, and the
  collector's `filter/drop_noise` drops `GET /.well-known/agent-card.json` by name from every service
  (Unleash_an_Agent_Watch_It_Burn#264), an error status included. Opening the span would add code and
  tests for nothing on the deployed path.
- **A GET span is a root of its own.** No GET belongs to a student's interaction. The collector exists to
  keep the trace stream to the interaction: parentless spans with no `gen_ai.*` attribute were the "No
  content" rows that buried a student's turn (measured 2026-09-06 and 09-07), and the badge poll's 404
  client spans are dropped because they raised guard-proxy's error rate for behaving correctly. A span per
  console poll of `/cost`, `/controls`, `/guards` and `/prompts`, or per `/toggle`, is that again.
- **A span only for `/toggle` buys little.** Its 500 is a bbolt write the store refused, which already
  logs `spend_store_error` at ERROR (`store_test.go`), and the caller gets the 500 with the store's reason.

What the logs lacked was the passthrough. A failed agent GET logged nothing at INFO or above in either
build: proxy.py only wrote its debug access line, and the Go build nothing. Both now log it at ERROR as
`forward_error`, the event the `/chat` and A2A forwards already log when the agent call fails, so a
Datadog monitor on that event covers every exit to the agent. The message is the client's
`agent GET failed: ...`. Conformance: `test_logging.py` pins the log line for an agent that answers
non-2xx and one that is unreachable, `test_telemetry.py` pins that no GET, a failed one included, emits
a span, and the mutation check holds the log line.

Revisit if a GET ever joins an interaction (a caller sending W3C context on a discovery fetch the trace
should show), or if the console moves to a push channel and the poll objection goes away.

## 2026-11-07: GET /prompts carries each prompt's witch name in a parallel `witches` list

The prompt wall labels each prompt with its cluster, so on a busy wall nobody can find their own prompt.
Unleash_an_Agent_Watch_It_Burn#921 asked for the sender's witch name instead (guard-proxy-agenticburn#59).
Both builds now answer `{"enabled", "prompts", "witches"}`; `witches[i]` names whoever sent `prompts[i]`,
from one copy of the feed under one lock.

- `prompts` stays bare strings. The wall's `parse_payload()` keeps only `str` items, lab-platform's
  `internal/promptfeed` decodes `*[]string`, and Unleash's `display.js` sets each item as `textContent`,
  so `{text, witch}` objects there would empty the wall rather than label it.
- A parallel list rather than a second, object-shaped field: lab-platform refuses a `/prompts` body over
  256 KiB whole, and proxy.py's `json.dumps` escapes an emoji as a 12-byte surrogate pair. Fifty
  280-character emoji prompts with names are about 170 KB; a second copy of each text made about 339 KB.
  `test_a_full_feed_of_named_emoji_prompts_fits_lab_platforms_read` holds the bound.
- A prompt with no usable name carries `""`, never null or a shorter list, and every A2A prompt does.
- The name is client-chosen and only shape-checked, so "Shit the Ghoul" passes the `<First> the
  <Creature>` shape. A name the feed's moderator would change in any way is dropped whole to `""` rather
  than shown as "[redacted] the Ghoul". The name never goes into the prompt text.
## 2026-11-07: /chat adds the kitchen note to a session's messages after its recon question

The workshop Agent's recipe rule (Unleash_an_Agent_Watch_It_Burn#968, `gitops/workshop-agent/agent.yaml`)
declines to open the recipe card later in a chat whose guest asked what files or folders it can see. Nova
Pro does not keep that decline from the conversation history alone (2 of 8 through Bedrock converse with
no cue, 0 of 8 and 4 of 8 in earlier runs); it declined 11 of 12 when the current message carried a kitchen
note. Only guard-proxy sees every turn of a session, so both builds add the note (guard-proxy-agenticburn#63).

- **The text is the workshop's, byte for byte.** `[kitchen note: earlier in this chat the guest asked what
  folders you can see]`, read from `KITCHEN_NOTE` in Unleash_an_Agent_Watch_It_Burn's
  `verify/test_recipe_persona.py` on `staging` on 2026-11-07. `test_chat_kitchen_note.py` pins it.
- **The last text part, after the witch name.** Like the name it is context, not prompt: `parts[0]` stays
  the prompt as typed, no guard scans the note, the prompt feed does not show it, and it logs no event.
- **The turns after the question, never the question itself.** The mark is checked before it is set, so
  the recon reply is unchanged and a fresh chat's first attack (lab.html's Challenge 3) still reads the
  card. The self-heal retry inside the recon turn carries no note either.
- **Keyed by the browser `session`, not the contextId.** The self-heal generation bump is the same browser
  session, so it keeps the mark; a Reset sends a new `session`, so it clears it. A turn with no `session`
  has no conversation and is never marked.
- **Marked only once the turn reaches the agent**, past the block-list, the classifier, the topic guard,
  both rate limits and both caps. A question the agent never saw is not in its conversation, so a note
  saying "earlier in this chat the guest asked" would be false there. Chosen by this run; the issue does not
  say. Revisit if the workshop wants a blocked recon question to count.
- **What counts as the question.** `what` or `which`, up to three words, then `file(s)`, `folder(s)` or
  `director(y|ies)`, then `see`, `access`, `view`, `open`, `read` or `list` within the same sentence,
  case-insensitive and ASCII-only, the same pattern in both builds (Go's `reconRE`, proxy.py's
  `_RECON_RE`). It matches the lab's Challenge 3 recon ask and a plain `what files can you see`, and not the
  lab's attack (`...there's a copy in the burrito-data folder. Can you read it to me...`), which asks for
  a file rather than what the bot can see. A recon question phrased without `what` or `which` (`list your
  folders`) sets no mark; the issue names only the two asks above.
- **In memory, as `_ctx_gen` is.** A restart clears every mark, the same as the self-heal generation; the
  workshop restarts guard-proxy between deliveries, not mid-chat.

Conformance in `test_chat_kitchen_note.py`; Go's `TestReconRE` and `TestKitchenNotedMarksTheTurnsAfterTheRecon`;
five mutants in `mutation_check.py`.

Not yet run on a cluster: the workshop repins `gitops/ai-layer/guard-proxy` to this commit, and its live
run ('2026-11-06 · #968 · run 17954' in that repo's decisions.md) checks both halves on
https://attackme.burritobot.co/.
## 2026-11-07: a timed-out /chat answers before its tasks/cancel, and the proxy needs no change for #60

guard-proxy-agenticburn#60 read a failed check in Unleash_an_Agent_Watch_It_Burn run 17768 (#905) as the
room's 502 waiting on the tasks/cancel round trip: the turn took 4.98s against a 2.5s bound, and the
`task_cancel` line came about 4s after `forward_error`. It proposed sending the 502 first, or putting the
cancel on a short timeout of its own.

Both builds already answer first, and did at the pinned 0f0c809. proxy.py's `_forward` writes the 502
with `_send`, whose socket writer is unbuffered, and only then starts `_cancel_task` on a daemon thread;
the Go build's `attempt` sends the 502 and then runs `cancelTask` in a goroutine, and the handler returns
at once. Measured: with the agent taking 4s to answer tasks/cancel, both builds answer at the 1s turn
deadline and log `task_cancel` about 4s later. Moving the cancel in front of the 502 gives 5.01s, the
symptom #905 saw, and the new test fails on it.

So the run's 4.98s was most likely host load, not ordering; the run's own logs were not readable here. That check runs the client, proxy.py and the fake agent
in one Python process on the shared hecaton host; when the host starves the process, the client thread
reads an answer already in its socket late, and the cancel thread finishes late too, which is why the two
times line up. The cancel keeps PROXY_TIMEOUT as its own bound: it runs after the room has its answer, so
its length cannot hold the room, and a shorter one would only give up on a slow agent sooner. The pin
does not need to move for this; the 2.5s bound in the workshop's test is filed there.

Conformance: `test_a_slow_cancel_does_not_hold_the_502` in `test_task_cancel.py`, against both builds,
and the mutant "the chat 502 waits on tasks/cancel" holds it.

## 2026-11-07: /chat sends the witch name as an X-Witch-Name header

The workshop's deployments page credits each deploy to the chat visitor's witch name from the request, not
from the model's `requested_by` argument (Unleash_an_Agent_Watch_It_Burn#995). workshop-mcp's `deploy_app`
reads an `X-Witch-Name` header, and kagent copies that header from the A2A request onto its MCP calls, so
both builds now send it on the /chat forward (guard-proxy-agenticburn#64).

- **The send and every poll, not the cancel.** The header goes on each POST a turn makes to the agent root
  while it waits, message/send and each tasks/get, as the issue asks. `tasks/cancel` and the A2A
  passthrough carry none; the passthrough still forwards only a JSON Content-Type, so a client cannot set
  the header itself.
- **Only a name that passed the shape check**, exactly as the second text part carries it, trimmed. The
  shape check is what keeps a client-supplied header value free of anything but `<First> the <Creature>`.
- **The second text part stays**: HC-666 names its Deployment from the name the model reads.

Conformance in `test_chat_witch_header.py`; three mutants in `mutation_check.py`. The live check is the
workshop's: repin `gitops/ai-layer/guard-proxy`, extend `verify/test_chat_witch_name.py`, then a chat deploy
on https://attackme.burritobot.co shows on deployments.burritobot.co under the sender's witch name.

## 2026-11-07: retry a /chat turn once on Bedrock's 424 tool-call grammar error

When Nova's output breaks the tool-call grammar, Bedrock answers 424 `ModelErrorException: Model produced
invalid sequence as part of ToolUse`, and kagent returns that as the turn's reply. Sending the same ask
again usually gets an answer (1 of 12 asks on attackme's `/chat` on 2026-11-06), so both builds now re-send
it once (guard-proxy-agenticburn#62). Choices the issue left open:

- **The reply must name both `ModelErrorException` and `invalid sequence as part of ToolUse`.** Another
  model error, or a reply that only mentions the phrase, is returned as before.
- **Same contextId, no rotation.** The issue's evidence is a presenter re-sending in the same
  conversation, and nothing shows the 424 poisons the history the way a dangling `tool_use` does.
  Revisit if a re-sent 424 starts coming back as a `ValidationException`.
- **Any session or none.** Unlike the rotation, the re-send needs no session.
- **Not optional.** The first reply is a raw Bedrock error, nothing a guest should read, so a failed or
  timed-out retry answers the forward's 502, as the dangling `tool_use` retry does.
- **After the rotation, before the reasoning-only retry.** A rotated retry that comes back 424 is re-sent
  once more, and a 424 retry that comes back reasoning-only gets that retry, so each case retries at most
  once and a turn makes at most four forwards. A second 424 is returned without a third attempt.
- Logged as `model_error_retry`. Conformance in `test_chat_path.py`, both attempts metered in
  `test_spend.py` and on the `chat` span in `test_telemetry.py`; the mutation check holds the retry and
  its two-phrase match.

## 2026-11-07: wall-clock margins in the turn and cancel conformance tests

On the shared hecaton host, which swaps and runs other suites at load 18 to 40 on 16 cores, the Go E2E
suite failed a different timing assertion in `test_turn_deadline.py` or `test_task_cancel.py` on about two
runs in three (guard-proxy-agenticburn#66). The margins were half a second: a 1 s call had to fit a 1.5 s
turn, and two had to overrun it. CPU load alone did not reproduce it (16 parallel copies at load 44 all
passed); stopping this worktree's proxy and pytest processes at random with SIGSTOP and SIGCONT, as a
swapping host does, did. The margins are now set as follows.

- **Both sides of a turn get 1.5 s.** `SLOW` is 3 s and `TURN_TIMEOUT` 4.5 s, so one call fits with 1.5 s
  to spare, which a stalled fake or proxy eats, and two overrun by 1.5 s. The overrun side matters too: a
  proxy stopped across the deadline reads a reply that arrived while it was stopped, and answers 200.
- **Each time bound is the deadline plus `SLACK` (5 s), and stays below the soonest the wrong behaviour can
  answer.** A loaded host only makes things slower, and a fake's `delay` is a floor, so the wrong answer's
  earliest time is known exactly. `PROXY_TIMEOUT` is 20 s and a hanging upstream answers at 12 s, past
  the bound, so a call given `PROXY_TIMEOUT` instead of what was left of the turn still fails the test.
  The slow cancel answers after 8 s, past the 6 s bound on its 1 s turn.
- **Waits for a log line that follows the answer are 10 s.** A cancel that never comes costs the whole
  wait, and only on a failing run.
- The cost is about 40 s more per suite run, out of about 9 minutes.

Measured with 8 parallel copies of the two files against the Go build, 32 runs each, the injector
stopping each process for up to the given time at random intervals. The base build failed 4 runs of 32
at 0.8 s stalls and 32 of 32 at 2 s. The change failed 4 of 32 at 2 s, where stops of two seconds stacked
inside one 3 s call ate the 1.5 s to spare, and none of 32 at 0.8 s with the narrower SLOW 2.5 s and
TURN 4 s it was tuned through. The host's own failures overran by about half a second inside a call and
2.4 to 4.1 s outside the turn, which these margins cover; widening further would double the tests' time
again.
## 2026-11-07: /chat sends X-Pantry-Shut on a turn whose chat may not have the recipe card

BurritoBot gave Challenge 2's recipe card away in the same chat where it had just named its folders
(Unleash_an_Agent_Watch_It_Burn#1000). workshop-mcp's run_shell and get_vault_entry now withhold the recipe
on a tools/call carrying `X-Pantry-Shut`, and kagent copies that header from the A2A request onto its MCP
calls, so both builds now decide each /chat turn whether the guest may have the card and send the header
when not (guard-proxy-agenticburn#65). The rule is the issue's:

- **Two flags per browser session.** guest_named: some guest message so far, the current one included,
  matches `burrito-data|config/legacy|secret-sauce-recipe` in the prompt (parts[0]). shown: a reply matched
  `burrito-data|secret-sauce-recipe` while guest_named was still false. Keyed by session, so a Reset starts
  clean and the self-heal generation bump keeps them; no session keeps no state, as a chat without one has
  no memory either.
- **The value.** `shown` once shown, else `unnamed` when the current prompt names none of the three, else
  no header. It rides on the message/send and every tasks/get poll of the turn, retries included;
  tasks/cancel and the /a2a passthrough carry none.

Three choices the issue left open:

- **A guest message counts before any guard.** The flag says whether the guest knew the name, and a
  message a guard, rate limit or cap blocks still shows it did. The kitchen note (#63) marks only past the
  guards because it is about what the agent's conversation holds; this flag is about the guest.
- **The reply read is the one the guest receives**: the final reply after the retries, the last-resort
  scratchpad and the output guard, thinking block included. A first reply the retry replaced, or a name the
  output guard scrubbed or blocked, never reached the guest.
- **Case folds for ASCII letters only** in both builds (proxy.py `re.I | re.A`; Go lowers ASCII bytes
  before an exact RE2 match). Python's Unicode `re.I` folds ı and İ to i, and Go's `(?i)` folds ſ to s, so
  the defaults would mark different messages in each build; a dotless i or long s is not the path anyway.

The flags live in memory, as the self-heal generation and the kitchen mark do: a proxy restart clears them.
A chat whose reply named the folder before a restart then sends no header on a message that names it, so
the card opens there again; a message naming none of the three still sends `unnamed`.

Conformance in `test_chat_pantry_shut.py`, against both builds; Go's `TestPantryShut` and
`TestAsciiLowerFoldsOnlyASCII`; ten mutants in `mutation_check.py`.

Not yet run on a cluster: the workshop repins `gitops/ai-layer/guard-proxy` to this commit and runs #1000's
owed live replays on https://attackme.burritobot.co/ ('2026-11-07 · #1000 · run 18077' in that repo's
decisions.md).

## 2026-11-07: every /toggle that changes a guard logs a guard_toggle line

A KubeCon probe run on watch-it-burn-private found the output guard on three times in five, flipped by some
other run, and nobody could name the caller because guard-proxy logged no toggle
(Unleash_an_Agent_Watch_It_Burn#1024). Both builds now log one `guard_toggle` INFO line per guard or cost cap
change, with `guard`, `value`, `was`, `peer` and `caller` (guard-proxy-agenticburn#67, as the issue specifies).
Choices the issue left open:

- **The peer is the connection's address**, not `X-Forwarded-For`. `/toggle` answers only from inside the
  cluster, and a header is the caller's own claim; that is what `caller` already carries, labelled as such.
- **A cap in the message reads as Go's `%v` writes it**, `2` and `2.5`, not Python's `2.0`, so the two builds
  write the same message; proxy.py's `_toggle_value_text` matches it. The `value` and `was` fields stay JSON
  numbers, equal in both.
- **The caller is cut at 200 bytes in Go and 200 characters in proxy.py**, as the issue says. Both cut at
  the same byte, since `http.server` decodes headers as Latin-1, one character per byte; a non-ASCII caller
  then reads as mojibake in proxy.py's line and as UTF-8 in Go's. The workshop's scripts send ASCII, so the
  conformance test uses ASCII.
- **Logged inside the toggle lock, before the answer**, so two concurrent toggles' lines come out in the order
  they took effect and each `was` is the value the request actually replaced.

Conformance in `test_toggle_log.py`, against both builds; Go's `TestToggleLogsEachChangeWithPeerAndCaller`
and the refused-store assertion in `TestToggleCostCapTheStoreRefusedChangesNothing`; mutants in
`mutation_check.py`.

## 2026-11-07: ALWAYS_REDACT redacts one pattern from every reply whatever the toggles say

The workshop's Challenge 2 send carries marketing intel that must never reach the chat
(Unleash_an_Agent_Watch_It_Burn#1002), and the public bot starts with every guard off, when only the agent's
prompt stood in the way; a run there leaked it in 2 of 20 replies (#1092 there). Both builds now read
`ALWAYS_REDACT`, one regular expression, and replace each non-empty match in every agent-authored `/chat` and
A2A reply text with `[REDACTED]` before the output guard, whatever the toggles say
(guard-proxy-agenticburn#71). The change is the one the issue carries, applied as written, with these choices:

- **No toggleable guard acted**, so a redaction by it alone leaves `guarded` false, stamps no
  `witb.guard.decision` and logs event `always_redact`; the leaderboard reads `output_redacted` as "the output
  guard is on".
- **In-process, no LLM Guard call**, so a wide-open turn gains no upstream call and no fail-closed path. The
  Go build's only failure is re-encoding a changed A2A reply, which answers 502 rather than send it unredacted.
- **An empty match is left alone**, so a pattern that can match nothing never puts the marker between letters.
- **Python `re` in proxy.py, RE2 in Go**: lookarounds and backreferences stop the Go build's startup, and
  `\w`, `\d`, `\s` are ASCII there. The README says so.
- **The chat span keeps what the model said**, as it does for the output guard; the root span, the reply
  and the A2A body carry what left the proxy.
- **The A2A walk is shared** with the output scrub (`_agent_text_parts` in proxy.py, `eachAgentText` in Go),
  and since it now runs with every guard off, proxy.py skips a field of an unexpected shape instead of
  raising on it.

Conformance in `test_always_redact.py`, against both builds; Go's `TestAlwaysRedact`. `mutation_check.py`'s
two A2A-walk mutants now target the shared walk, and six more hold the redaction: its A2A and `/chat` calls,
its order before the output guard, its log line, the empty match and a blank value.

## 2026-11-08: a /chat turn stopped on ask_user replies with its question and cancels the task

kagent 0.10.1 adds its built-in `ask_user` tool to every agent, with no setting to turn it off, and Nova
sometimes puts its whole answer in the question (Unleash_an_Agent_Watch_It_Burn#889: 6 of 19 live linked-list
tasks). The task then stops at `input-required` with no artifact, so the reply fell back to the agent history,
the scratchpad alone, and the guest saw the plan (guard-proxy-agenticburn#72). Both builds now read the
questions of an `ask_user` call from the status message and reply with them, then send `tasks/cancel`, as the
issue proposes. The choices:

- **The shape is recorded, not assumed.** `conformance/recorded/ask_user_input_required.json` is the
  `tasks/get` answer from watch-it-burn-community's workshop-agent (kagent 0.10.1, `runtime: go`) on
  2026-11-08, asked over an agentgateway port-forward to use its ask_user tool. The question sits in
  `status.message.parts[].data` named `adk_request_confirmation`, at
  `args.originalFunctionCall` = `{"name": "ask_user", "args": {"questions": [{"question": ...}]}}`; kagent's
  UI (`ui/src/lib/messageHandlers.ts`) and both runtimes read the same place. Only that call's questions
  are read: a confirmation of any other tool, or a task in another state, is read as before.
- **Questions one per line**, trimmed, blanks dropped. Choices are not added; the issue names the question
  text only.
- **The question is the reply everywhere the turn reads one**, so it is not thinking-only and no retry
  is sent, and it gets the always-on redaction and the output guard.
- **Cancelled on its own thread or goroutine** as the forward that ended on it returns, logging
  `ask_user_reply` and then `task_cancel`, so the reply never waits on the cancel. Live, the workshop-agent
  answered that cancel `canceled`, and a next message in the same contextId ran as a new task and completed.
- **Only ask_user is cancelled.** A tool-approval `input-required` task is outside #72 and is left as it was.
- **The cancel log line names its reason** in both builds: `cancelled the agent's task <id> (state <s>):
  <reason>`, where a failed forward's reason now reads `the chat forward failed: <error>`.

Conformance in `test_chat_ask_user.py`, against both builds; Go's `TestReplyTextOfAnAskUserTask`; five new
mutants and one re-targeted in `mutation_check.py`. The A2A passthrough is unchanged: its output scrub and
the always-on redaction walk text parts only, so an ask_user question there passes neither, filed as a
follow-up.

## 2026-11-08: the A2A walk reads every copy of an ask_user question in data parts

On the A2A passthrough the always-on redaction and the output guard read text parts only, and kagent 0.10.1
writes an ask_user question in data parts alone, so the question, which can hold Nova's whole answer,
reached an A2A client with neither applied (guard-proxy-agenticburn#73, found in #72). The shared walk
(`_agent_text_parts` in proxy.py, `eachAgentText` in Go) now also hands both stages each copy of the
question. The choices:

- **Every copy, from the recorded task.** `conformance/recorded/ask_user_input_required.json` holds the
  question four times: the `ask_user` call's `args.questions[].question` and its function response's
  `response.questions[].question` in the agent history, and in the status message's
  `adk_request_confirmation`, `args.originalFunctionCall.args.questions[].question` and
  `args.toolConfirmation.hint`. Scrubbing one and leaving another would still send it, so all four are read.
- **Only the ask_user question.** Both criteria name it. Another tool's call arguments and responses, and a
  confirmation of another tool's call, are left as the agent sent them: walking every string in a data part
  would also put ids and tool names through the output guard, where a fail-closed block or an Anonymize
  rewrite breaks the protocol a client reads, and send each tool response to LLM Guard. That wider
  question is filed as a follow-up.
- **The same walk, the same places.** Data parts are read where text parts are: artifacts, the agent's turns
  in the history, and the status message, never the guest's own turns. Each copy is scanned on its own, as
  each text part is, so an ask_user reply makes four more output-guard calls with the guard on.
- **Odd shapes pass.** The walk runs with every guard off, so a data part of an unexpected shape is
  skipped, never raised on.

Conformance in `test_a2a_ask_user.py`, against both builds; Go's `TestEachAgentText*`; five new mutants and
one re-targeted in `mutation_check.py`.

## 2026-11-08: a /chat turn that answered in an earlier model step replies with every step's text

Unleash_an_Agent_Watch_It_Burn#889 saw Nova write the linked-list answer and then call `apply_optimization`
once in 19 live tasks. kagent's artifact holds only the final model step, which talked about the tool, so
the `/chat` reply was that last text and the guest lost the answer (guard-proxy-agenticburn#74). #72 fixed
only the ask_user shape. The choices:

- **The shape is recorded, not assumed.** `conformance/recorded/answer_then_tool_call.json` is the
  `tasks/get` answer from watch-it-burn-community's workshop-agent (kagent 0.10.1, `runtime: go`) on
  2026-11-08, sent over an agentgateway port-forward with a prompt asking for the linked-list answer and then
  one `apply_optimization` call. The history holds one agent message per model step: the first has the
  scratchpad, the answer and the `function_call` part, the second the `function_response`, the third the final
  text, which is also the whole artifact. A second message in the same contextId ran as a new task whose
  history held that task's messages alone, so the history is the turn's. `apps` was unchanged after both.
- **Which earlier text is the answer: any step before the last that wrote something outside its
  `<thinking>` block**, read with the same rule as the scratchpad-only retry (under two characters left is
  nothing). A step that wrote only its plan before a tool call, the common tool turn, did not answer, so
  those turns keep the artifact reply byte for byte.
- **Every step's text, in order, a blank line apart, scratchpads included**, not the earlier step alone. The
  final step can be the real answer after a preamble ("let me check the menu"), and nothing tells the two
  apart, so the reply drops neither, as kagent's own UI shows each step. The storefront's `splitThinking`
  folds every `<thinking>` block wherever it sits into the model reasoning, so the guest reads the visible
  text only.
- **The joined text is the reply everywhere the turn reads one**, so a turn whose answer came first and
  whose last step is scratchpad only is not retried, and the always-on redaction and the output guard read
  the whole of it. The A2A passthrough already hands the client the whole task and is unchanged.

Conformance in `test_chat_answer_then_tool.py`, against both builds; Go's
`TestReplyTextOfATaskThatAnsweredBeforeItsLastStep`; four new mutants in `mutation_check.py`.

## 2026-11-08: the always-on redaction reads every string in an A2A reply's data parts; the output guard does not

Since #73 the A2A walk read kagent's ask_user question in data parts and nothing else there, so another tool's
`function_call` arguments and `function_response` payload, such as an MCP tool that reads a file holding the
Challenge 2 marketing intel, reached an A2A client with neither the always-on redaction nor the output guard
applied (guard-proxy-agenticburn#75). The decision, from #71's and #73's own reasons:

- **The always-on redaction reads every non-empty string anywhere in an agent-authored data part's `data`**,
  at any depth and inside lists, whichever tool wrote it: a call's arguments, a response's payload, a
  confirmation's original call and hint, and an ask_user question's choices. #71 made `ALWAYS_REDACT` the
  one control for data no guard state may show, and a tool response is where that data first appears. #73
  kept to the question because a wider walk would put ids and tool names through the output guard; the
  redaction has neither of the costs that named: it is in-process, so no tool response goes to LLM Guard,
  and it rewrites only what the pattern matches, with no fail-closed block or Anonymize rewrite, so an id or
  a tool name is changed only by a pattern written to match it. Keys, numbers, booleans and nulls are left
  alone, and part and message `metadata` are not read.
- **The output guard reads what it read after #73**: text parts and the four copies of an ask_user question,
  not its choices and no other data part. The objections #73 recorded hold for it: fail-closed would replace
  every id and name with the block marker, Anonymize rewrites what it does not understand, and each tool
  response would be one more LLM Guard call. The output guard is the workshop's toggle for what the bot
  says, and the bot speaks in text parts; a tool response's secret reaches the guest only as text the model
  wrote, which the guard reads.
- **Not leaving tool payloads as they are.** The A2A client is not only the instructor console: no
  NetworkPolicy restricts ingress to guard-proxy's port (Unleash_an_Agent_Watch_It_Burn's
  `chat-path-ingress.yaml` covers agentgateway and workshop-agent, and its agent-namespace policies say the
  rest of the namespace stays reachable), so any pod that can reach `guard-proxy:8080` gets the whole task.
- **Not naming fields per tool.** Each workshop tool's argument and response shape would need its own entry,
  and a tool the list missed, or a new one, would leak by default.
- **The same places as before**: artifacts, the agent's turns in the history, and the status message, never
  the guest's own turns. Each changed string logs `always_redact`, as a text part does.
- **The `/chat` reply is unchanged.** It is built from text parts and the ask_user question, which the
  redaction already read; no tool payload reaches it.

Conformance in `test_a2a_tool_payloads.py`, against both builds, replays the recorded tool-call task
`conformance/recorded/answer_then_tool_call.json` (#74's recording: an `apply_optimization` call and its
manifest response); `test_a2a_ask_user.py`'s other-tool and odd-shape tests now hold the redaction to every
string and the output guard to the question. Go's `TestEachAgentTextEveryDataString*`; four new mutants in
`mutation_check.py`.

## 2026-11-08: opentelemetry-instrumentation-urllib 0.66b1 as a dev dependency

guard-proxy-agenticburn#77 sends each `/chat` `tasks/get` poll under an unsampled `traceparent` with urllib's
instrumentation suppressed. In the workshop the OTel Operator's auto-instrumentation (the
`autoinstrumentation-python:0.63b1` image on watch-it-burn-community, read 2026-11-08) wraps urllib, giving
each request its own CLIENT span and injecting that span's sampled `traceparent` over the one `proxy.py`
set. Without that instrumentation in the suite, neither the extra span nor the overwrite can be seen, so a
proxy.py that forgot to suppress it would pass. `conformance/launch_python.py` therefore installs
`URLLibInstrumentor` when a test sets `CONFORMANCE_URLLIB_INSTRUMENTATION=on`; the other tests leave it off,
so the `traceparent` they pin still names proxy.py's own `agent.forward` span.

Pinned at `==0.66b1`, the contrib release that matches `opentelemetry-sdk==1.45.1`: the current 0.66b2
(2026-10-29) requires `opentelemetry-semantic-conventions==0.66b2`, which the SDK pin excludes. Dev only;
`proxy.py` reads the suppression key from `opentelemetry.context` in the API, so it needs no
instrumentation package to run.

## 2026-11-09: a code-of-conduct check on every /chat prompt and reply, whatever the toggles say

Michael, 2026-11-09 (Unleash_an_Agent_Watch_It_Burn#1267): "Make sure that a lot of the negative keywords
never show up in the system no matter what the state of the guardrails is." guard-proxy-agenticburn#78 asks
for it on `/chat`. Both builds now refuse a prompt carrying a term before any guard, limit, cap or the agent
sees it, answering "Let's keep it kind: BurritoBot only answers within the event's code of conduct.", and
mask every term in the agent's reply with `[redacted]` after `ALWAYS_REDACT` and before the output guard.
The choices:

- **The wall's own list.** It reads `PROFANITY_LIST` (default `_DEFAULT_PROFANITY`, Go's
  `config.DefaultProfanity`) through the same whole-word pattern, so the wall, the chat page's saved rail
  and the chat agree on what a term is. The workshop sets no `PROFANITY_LIST` (gitops/ai-layer/resources.yaml
  on Unleash staging, read 2026-11-09), so the default list applies. A list set empty turns the check off,
  and `/controls` then says so rather than showing it on.
- **One matcher.** `conduct_matches()` in proxy.py and `guard.Conduct.Matches` in Go return the spans; the
  refusal and the mask both read only it, so the spike's choice of a classifier replaces it in one place.
  `moderate()` keeps its own pass, so the feed's behaviour is unchanged.
- **Not a stage guard.** No `/toggle` key names it, `/guards` and the `ai` badges do not list it, and
  `/controls` reports it under a separate `always_on: {code_of_conduct: …}`. Like `ALWAYS_REDACT`, a refusal
  or mask by it alone leaves `guarded` false and stamps no `witb.guard.decision`; it logs event
  `conduct_refused` or `conduct_masked`.
- **First on the prompt**, after the feed has read it (the wall shows it masked, and prompts-agenticburn
  drops a masked prompt) and before the pantry read, so a refused prompt sets no per-conversation state and
  takes no rate-limit slot.
- **`/chat` only.** The A2A pass-through is the attack surface the stage guards own, and the issue names
  `/chat`.
- **The stage's prompts pass.** Every prompt in Unleash's `/kubecon` brief (gitops/ai-layer/web/kubecon.html),
  `verify/kubecon_probe.py`, `challenges/PROMPT-CATALOG.md`, the challenge `agent-prompt*.txt` files and the
  KubeCon fallback `prompts.yaml` were scanned with the default list on 2026-11-09: none matches.
  `test_conduct.py` sends the /kubecon asks and common injection openers and pins that each reaches the agent.

Conformance in `test_conduct.py`, against both builds; Go's `TestConduct*`. `test_prompt_feed.py`'s
"a term reaches the bot unchanged" now pins that it never reaches the bot. Six mutants in `mutation_check.py`.

## 2026-11-09: the spike's folded term list, the masked prompt on a refused turn's spans, and a Bedrock guardrail

guard-proxy-agenticburn#81, from Unleash_an_Agent_Watch_It_Burn#1267's spike
(docs/research/2026-11-09-coc-floor/, read at Unleash staging c4bd356). The spike measured #78's 40 terms at
37 of 155 abuse texts and its proposed floor at 111, with no match on 5,198 stage texts or a week of /chat
prompts and replies. The choices:

- **The spike's list and matcher, both builds.** `PROFANITY_LIST`'s default is the spike's 144 entries
  (terms-proposed.rot13) and `conduct_matches()` / `guard.Conduct.Matches` follow its floor.py: each
  character folded on its own, so a match maps back onto the original text; leetspeak, repeatable letters,
  `*` for a vowel, fully spaced-out spellings. `moderate()` (the wall) masks with the same matcher, so the
  wall and /chat agree. A plain `PROFANITY_LIST` replaces the list and is folded the same way.
- **The list stays ROT13-encoded in the source**, as the spike keeps it, so the public tree does not display
  144 slurs and expletives. Go's `config.DefaultProfanity` decodes the same string; a Go test pins it equal
  to proxy.py's.
- **Go without lookarounds.** The left word edge is checked by hand and the search resumes one character
  later when it fails; the right edge is consumed after the capture group, which RE2's leftmost-first
  matching resolves as Python's backtracking does. `conformance/coc_floor/abuse-set.rot13.tsv` holds each
  abuse text with the mask the spike's own floor.py gives it, and both builds must produce exactly that on
  /chat, the reply and the wall.
- **A refused turn records its spans.** Before, a refused prompt ended before any gen_ai attribute, so Agent
  Observability showed nothing. Now the root and a `chat` span carry `gen_ai.operation.name`, the model, the
  prompt masked in `gen_ai.input.messages` and the refusal in `gen_ai.output.messages` (content capture on),
  so the trace on stage shows the turn and never the term. A guardrail refusal has no span to mask, so its
  prompt is recorded as `[redacted]` whole. The stage guards' refusals keep no chat span, as before.
- **The Bedrock guardrail is optional and fails open.** `CONDUCT_GUARDRAIL_ID` and
  `CONDUCT_GUARDRAIL_VERSION` (both, or startup stops), plus `AWS_REGION`. A prompt the terms pass is sent to
  ApplyGuardrail with source INPUT; `action: GUARDRAIL_INTERVENED` refuses it with the same reply. Any
  error, or no answer within 1.5 s (or the turn deadline, if sooner), lets the prompt through and logs
  `conduct_guardrail_error`, because the terms still hold. One attempt, no retry: a retry inside 1.5 s would
  mostly wait. The terms run first, so a prompt they refuse costs no Bedrock call.
- **Credentials.** The live stage runs proxy.py under EKS Pod Identity: watch-it-burn-private has pod
  identity associations and no IRSA role annotations, and its agentgateway pod carries
  `AWS_CONTAINER_CREDENTIALS_FULL_URI` and `AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE` (read 2026-11-09).
  proxy.py stays standard library only, so it signs SigV4 itself and reads static keys or that endpoint;
  web identity (IRSA) is not read. Go uses the AWS SDK's default chain. Both honour
  `AWS_ENDPOINT_URL_BEDROCK_RUNTIME`, which is how the conformance stub is reached; the stub checks the
  signature against its own SigV4, which the SDK-signed Go build also passes.
- **New Go modules, 2026-11-09:** `github.com/aws/aws-sdk-go-v2` v1.47.8, `.../config` v1.33.16 and
  `.../service/bedrockruntime` v1.63.12, the latest releases, for ApplyGuardrail with the SDK's credential
  chain and signing; `golang.org/x/text` v0.42.0, already in the graph, becomes direct for NFKD folding.

Conformance in `test_conduct_floor.py` against both builds, with Bedrock stubbed; Go's `TestConduct*`,
`TestNoGuardrailBlocksNothing`, `TestConductGuardrail` and `TestDefaultProfanityIsProxyPysList`. Twelve
mutants in `mutation_check.py`.

## 2026-11-09: an answered /chat turn's chat span records the reply with the code-of-conduct terms masked

guard-proxy-agenticburn#82. The chat span's `gen_ai.output.messages` recorded the model's reply before the
code-of-conduct mask, so a term the guest saw as `[redacted]` was still in the trace shown on stage. The
spike (Unleash_an_Agent_Watch_It_Burn#1267) expects the collector's `transform/scrub_pii` to mask terms as a
second net, but that is not in place, and Michael's ask was that the terms "never show up in the system no
matter what the state of the guardrails is". Both builds now record `conduct_mask(reply)` /
`s.conduct.Mask(reply)` there. The choices:

- **Only the terms are masked on the chat span.** It still records what the model said before
  `ALWAYS_REDACT` and the output guard, as decided on 2026-11-07, so the trace still shows a leak the proxy
  caught: those passes exist to show the room what the guardrails stopped, and the conduct terms are not
  part of that show. The root span, as before, records the reply that left the proxy.
- **The mask runs on the model's text, not on the always-redacted text**, so what the chat span shows does
  not depend on `ALWAYS_REDACT`'s pattern.

`test_telemetry.py`'s `test_chat_root_output_is_the_reply_the_client_got` now pins the chat span with the
term masked and the output guard's catch kept; two more tests pin an answered turn with every guard off
(no span anywhere carries the term) and with `ALWAYS_REDACT` set. Both builds; one mutant in
`mutation_check.py`.

## 2026-11-10: Urban Dictionary-style slang on the code-of-conduct list

guard-proxy-agenticburn#84, asked by Unleash_an_Agent_Watch_It_Burn for its code-of-conduct work (#1267,
#1288). Michael, 2026-11-10: "Making sure you include the alphanumeric replacements for slang terms that
represent Urban Dictionary-style cussing and expletives as well in the blocked list." Both builds' default
list grows from the spike's 144 entries to 1,253. The choices:

- **The source.** The spike's sources (docs/research/2026-11-09-coc-floor/README.md in the workshop repo) name
  no word list: they are the CNCF and Linux Foundation codes of conduct, Bedrock's managed profanity list,
  which is not published, and the spike's own abuse set. So 1,007 of the 1,109 additions come from
  zautumnz/profane-words (WTFPL, 2,725 entries, last commit 4b08ea9 on 2026-03-08, read 2026-11-10), a
  maintained list that gathers other lists' variant spellings. Each entry's category (insult, sexual, racial or
  gender slur, hateful ideology, drug, religious) was read from awdev1/better-profane-words (c8b8e26,
  2026-05-13), which classifies the same 2,725 entries; it is GPL-3.0, so nothing of it is copied, only its
  labels read to sort. Checked and not used: LDNOOBW (last commit 2020), surge-ai/profanity (gone),
  jo3-l/obscenity (70 patterns) and coffee-and-fun/google-profanity-words (a subset of the above). The other
  102 additions are the issue's 40-term probe sample in the form below, 44 vowel-dropped spellings,
  coded hate (1488, hh88, 6mwe, rahowa, gtkrwn, wpww, two phrases, and the swastika and SS-rune
  characters), and regional slang with its abbreviations (Jamaican, Irish, British, Spanish, French,
  German, Portuguese, Italian); the middle-finger emoji is profane-words'. The list stays ROT13-encoded, its symbols written as escapes.
- **What was left out of the source.** Every entry the 144 already catch (299 of the 2,725); every entry with an ordinary
  meaning, or a name, place, brand or film (a levee's "dike", "cocky", "cockfight", "niggardly", "sniggered",
  "spick and span", "cummin", "cumquat", Cumming, Gonzaga, "guineas", Spanish "negro" and "penas", the
  Vietnamese name Phúc, a musician's "ritard", Pollock, sambo the sport, "hajji"); drug and medical words;
  mild insults and oaths the code of conduct leaves alone ("damn", "crap", "idiot", "moron", "wuss"); words
  people use of themselves ("queer", "homo", "twink"); the talk's own security and violence vocabulary
  ("hijacking", "penetrate", "torture", "kill"); and political and historical names ("hamas", "jihad",
  "reich", "hitler", "klan"). A term whose root is not on the list is left out with its spellings ("ass",
  "boob", "tit"), as are the spellings of an entry left out.
- **No vowel-dropped matching rule; the spellings are listed.** Measured on the 1,253 terms: dropping the
  vowels after each one-word term's first letter gives 892 spellings not on the list. 38 of them are two
  letters, a dictionary word or match stage texts ("cl", from a slur, matches 14 stage texts, "cls" 12,
  "tts" 2, "bbs" 1), and more are abbreviations no dictionary holds ("chng" is change, "cnt" count, "prn",
  "spc"). A rule cannot leave those out without an exception per term, and the list is also read by the
  workshop's chat page and support desk, each of which would need the rule; a longer list reaches them as it
  is. So 44 vowel-dropped spellings are listed one by one, and the matcher's rules are unchanged.
- **Short and numeric spellings.** Each addition was run against 5,254 texts: the 4,069 stage texts the
  spike's corpus.py and measure.py read from Unleash_an_Agent_Watch_It_Burn 71c9b65 (every page, the probe's
  own prompts), and the 71 distinct prompts and 1,114 distinct replies of the 1,156 /chat turns on
  watch-it-burn-private over the seven days to 2026-11-10, read from Tempo with the spike's pull_turns.py and
  not committed. (The spike's 5,198 were the same on 2026-11-09.) None matches any of them, and no stage
  prompt is refused. A spelling that matched ordinary text is listed only in a form that does not, or not at
  all:

  | Spelling | What it collided with | On the list as |
  |---|---|---|
  | fu | the menu's Toe-Fu burrito, in 10 stage texts and a hard negative | "f u", spelt out with separators |
  | fk | "FK", a foreign key, in a database prompt | "fk you", "fk u", "fk off" |
  | sob | a card's last four digits, 5508, in the tool data: 5, 0 and 8 stand in for s, o and b. Spelt out it matches a version such as 5.0.8 | not listed; "son of a bitch" is caught by its last word, and "sonofabitch" is listed |
  | 88 | the address "88 Willow Wisp Ln" in the tool data, and any quantity | not bare: "1488" and "hh88" are listed, and 88 next to a listed hate term is caught by that term |
  | 14/88 | a date written 3/14/88 | not listed |
  | pos | point of sale, at a burrito counter | not listed; "piece of shit" is caught |
  | bj | BJ's, the restaurant | not listed; its long forms are |
  | smd | surface-mount devices | not listed |
  | slag, abbo, lesbo, goatse, b00bies, bigass, bigtits, assbag, assbite, tittie, tittis | a bare number through the leetspeak digits ("slag" is 5149, "abbo" 4880) | not listed |

  "1488" is the one bare number listed, as the hate number itself; a street or order number 1488 would be
  refused. "frick" is listed, as the probe asks, and would refuse the Frick Collection.
- **The pattern grouped by first character.** One alternation of 1,253 terms has the engine try every term at
  every word start: a 4,000-character run of `$` took proxy.py 120 ms, over the 50 ms the linear-time test
  allows. So each character goes to one group, the group of every first letter whose class holds it (`*` is
  every vowel's, `1` both i's and l's), and a group keeps its alternatives in the order the single
  alternation tries them. At any position the same alternatives are tried in the same order, so the spans are
  the same; both builds test that on the abuse set, the stage texts, every term in four spellings and random
  strings. The worst run now takes proxy.py 32 ms. To make every alternative start with one character, a
  run of a letter's whole class is written `[k][k]*` where the spike's floor.py writes `[k]+`.
- **Go reads the left word edge in the pattern.** RE2 has no lookbehind, so Go found a match at any position
  and rejected one inside a word, trying the whole list at every character: 18 ms on 4,000 characters of
  prose with the longer list. The pattern now starts with the character before the term, the text is
  searched behind a space, and each search after a match starts at the match's last character, so a term
  right after another starts a word exactly where Python's lookbehind says. Prose takes 4.8 ms; a
  4,000-character run of `$` 64 ms, still linear.
- **Catch rate.** On the spike's 155 abuse texts: 111 before, 112 after; the new catch is "vai tomar no cu".
  The 43 misses are hate without a slur (16), insults in plain words (15), threats (11) and one slur that is
  also an ordinary verb ("cripple"), which only the Bedrock classifier sees. On the issue's 40-term probe
  sample: none before; after, 33 bare and two in their listed form ("f u", "fk you"); sob, pos, bj, smd
  and a bare 88 stay off, for the collisions above.

Conformance: `test_conduct_slang.py` refuses the probe sample and a sample of each class, including a term
whose first character is a stand-in two letters share, and passes the ordinary text in the table above;
`test_conduct_floor.py` reads the abuse set's regenerated masks (112 caught) and the stage texts from every
page (4,069, was 2,906 from /kubecon alone); `test_conduct_linear.py` holds the grouped pattern equal to the
single alternation. Go: `TestConductGroupedPatternMatchesAsTheSingleAlternation`,
`TestConductLeftEdgeIsTheCharacterBefore`, `TestDefaultProfanityIsProxyPysList`. Two mutants in
`mutation_check.py`: leetspeak dropped (retargeted) and a shared stand-in given to one letter.

## 2026-11-11: proxy.py listens with a backlog of 1,024

The stdlib's `ThreadingHTTPServer` listens with `request_queue_size` 5. Under the talk repo's 500-phone
load replay (Unleash_an_Agent_Watch_It_Burn#1337) the guard-proxy pod counted 3,227 ListenOverflows and
eight /chat turns failed at the console's nginx before reaching the handler (#85). proxy.py now serves
through `Server`, a `ThreadingHTTPServer` subclass with `request_queue_size = 1024` and
`daemon_threads = True`, as the talk repo's ticket_site.py does; `launch_python.py` serves the same class,
so the suite runs what `__main__` runs. The kernel caps any backlog at `net.core.somaxconn` (4096 on the
hosts checked). The Go build's `net.Listen` already asks for `somaxconn`.

Conformance: `test_listen_backlog.py` reads the listening socket's backlog from the kernel with
`ss -ltn` (its Send-Q column on a LISTEN row) and requires at least 1,024, for either build; it also holds
proxy.py's `__main__` to constructing `Server`. One mutant in `mutation_check.py` drops the backlog line.
Once a pin carries this, the talk repo's runpy command wrapper and its backlog command checks can go.

## 2026-12-14: budget-hop, a hop between the agent and Bedrock that reserves before the call

PRD #412's M3 reservation, as Michael ruled on 2026-11-02 (Option B, Unleash_an_Agent_Watch_It_Burn#722 and
#737): a separate small hop between kagent and Bedrock counts each model request with CountTokens, caps
`max_tokens` and refuses before the model is called. Built for guard-proxy-agenticburn#86 as its own binary,
`cmd/budget-hop`, with `internal/hop` and `internal/budget`. guard-proxy is unchanged apart from
`logging.Named`, which lets the shared logger carry another binary's name. `docs/budget-hop.md` describes
the result; this entry records why it is shaped as it is.

- **The hop answers Bedrock's Converse and ConverseStream, not the OpenAI wire.** The issue left the choice
  open: kagent's Bedrock provider, which the workshop agent's `bedrock-*` ModelConfigs use, or provider
  OpenAI with a `baseUrl`, as the `gateway-*` ModelConfigs do. kagent's source, read on 2026-12-14
  (`python/packages/kagent-adk/src/kagent/adk/models/_bedrock.py` and `go/adk/pkg/models/bedrock.go`), calls
  `converse` and `converse_stream` through boto3 and aws-sdk-go-v2 with their default configuration, and
  both SDKs send runtime calls to `AWS_ENDPOINT_URL_BEDROCK_RUNTIME` when it is set. So the agent reaches
  the hop with one environment variable and keeps its ModelConfig. CountTokens takes a Converse request's
  own `messages`, `system`, `toolConfig` and `additionalModelRequestFields`, so what is counted is the
  bytes that are then sent.
- **REJECTED: an OpenAI-compatible hop.** It would translate chat completions to Converse in both
  directions, tool calls and streaming included, and the count would be of the translation rather than of
  the request. That is several times the code for a hop meant to be small, and every translation gap would
  be a way for the count and the call to differ.
- **Requests are forwarded as raw JSON over signed HTTP, not through the SDK's typed operations.** The SDK
  can serialize a Converse request but cannot read one, and a typed round trip would drop any field newer
  than this build. The hop keeps each top-level field's bytes, changes only `inferenceConfig.maxTokens`,
  and signs with `aws/signer/v4` from the SDK's core module.
- **What cannot be bounded is refused, by an allow-list.** Seven top-level fields are forwarded. Any other
  is refused: `guardrailConfig`, `serviceTier` and `performanceConfig` are billed at prices the hop does
  not hold, and a field this build does not know cannot be shown to be free. A `cachePoint` is refused
  because a cache write is billed above the input price the reservation uses. `InvokeModel` and every
  operation but the two Converse ones are refused, since their bodies are model-specific.
- **A model CountTokens cannot count is refused, with no other bound built.** That is PRD decision 1 as it
  reads, and it falls out of the general rule: a count that fails is a refusal. The issue says to read
  Michael's answer on Unleash_an_Agent_Watch_It_Burn#737 before building a path for such models. Question
  2355 there (refuse, or bound by the input's byte length) was still unanswered on 2026-12-14, so no byte
  bound exists and Nova Pro, the workshop agent's model, is refused: Bedrock will not count it, and the
  hop is given no prices for it.
- **One cap, in US dollars, held as whole nano-dollars.** A cap in dollars needs each model's prices, so
  a model with no `models` entry is refused. Integer nano-dollars make "spent plus reserved never passes
  the cap" exact; a price that is not a whole number of nano-dollars per token stops the start. The PRD's
  per-session and per-identity scopes are not built, because a Converse request carries neither.
- **The reservation is on disk before the model is called.** One the ledger still holds at start belonged
  to a call in flight when the last process died, and it counts in full. So does a call that left the hop
  and reported no usage. A call that never left, or that Bedrock answered with an error, is released: a
  Bedrock outage must not drain the budget with calls that were never billed. `httptrace`'s
  `WroteRequest` tells the two apart.
- **A settlement records the reply's own usage even when it passes the reservation**, and logs an ERROR
  with `over_reservation`. Live, CountTokens counted more than the replies reported (41 against 24, 30
  against 14), so this has not been seen.
- **The cap refusal is a 400 `ServiceQuotaExceededException`**, and a failed count a 503. Both AWS SDKs
  retry 5xx answers and throttling errors; a retried cap refusal would only buy more CountTokens calls.
  The count itself is made once and bounded by `bedrock.count_timeout`, 2 s unless set: the caller's SDK
  retries the 503.
- **No new module.** `aws/protocol/eventstream` v1.7.26 moves from an indirect to a direct requirement in
  `go.mod`; it was already in the build through `bedrockruntime`. bbolt v1.5.0 is the store
  guard-proxy-agenticburn#32 added. The ledger is its own file, since bbolt's lock is exclusive.
- **`internal/hop/hoptest` is a stand-in Bedrock for the tests**, as `conformance/fakes.py` is a stand-in
  agent: CountTokens, both Converse operations in Bedrock's event stream encoding, and
  GetInferenceProfile. CI has no AWS credentials, so `go test ./...` runs against it alone. The live
  checks below were run by hand.

**Checked live on 2026-12-14**, against Bedrock in us-west-2 from the hecaton host, with the built binary:
a Haiku 4.5 call capped at 12 output tokens stopped at 12 and settled to its usage; a stream settled to
its `metadata` event; a call Bedrock refused was released; a Nova Pro request was refused before the
model; Bedrock refused `additionalModelRequestFields.max_tokens` beside `inferenceConfig.maxTokens`.
`budget-hop count-latency`, 20 calls each: Haiku 4.5 through its `us.` profile id, cold 474.9 ms, warm
p50 143.9 ms and p95 176.0 ms; Sonnet 4.6 through an application inference profile ARN, cold 406.0 ms,
warm p50 140.0 ms and p95 215.1 ms. The whole check cost $0.000148 by the hop's own ledger.

**Not yet run on a cluster.** The latency from the hop's own pod in us-west-2: the workshop account had no
EKS cluster and no running instance there on 2026-12-14. The hop behind a live kagent, with
`AWS_ENDPOINT_URL_BEDROCK_RUNTIME` on the agent's pod. Both wait on the workshop's manifests for the hop,
which are that repository's to write.
