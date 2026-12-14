# Release notes

What each guard-proxy build a consumer can pin changes, newest first, naming its commit. The workshop
repo repins its `gitops/ai-layer/guard-proxy` submodule from these entries.

## 2026-12-14: budget-hop, a second binary that bounds each model call under a spend cap

A new binary, `cmd/budget-hop` (guard-proxy-agenticburn#86, PRD #412 M3 Option B), on the branch for #86
until it is promoted. guard-proxy itself does not change, so a repin for this entry alone changes nothing
the workshop runs.

- `budget-hop` sits between the agent and Bedrock and answers `Converse` and `ConverseStream`. It counts
  each request with CountTokens, reserves the counted input plus `maxTokens` under `cap_usd`, lowers
  `maxTokens` to what the cap still buys, refuses a request the cap has no room for or that it cannot
  count, and settles to the reply's usage in its own bbolt ledger, which a restart keeps.
- Nothing deploys it yet. It needs its own Deployment, volume and role, and
  `AWS_ENDPOINT_URL_BEDROCK_RUNTIME` on the agent's pod; [budget-hop.md](budget-hop.md) has the config.
- It refuses every model CountTokens cannot count, Nova Pro among them, until question 2355 on
  Unleash_an_Agent_Watch_It_Burn#737 says otherwise. Do not put the workshop agent behind it on Nova.

## 2026-11-10: Urban Dictionary-style slang on the code-of-conduct list

Both builds (guard-proxy-agenticburn#84, asked by Unleash_an_Agent_Watch_It_Burn for #1267 and #1288), on the
branch for #84 until it is promoted. Repin the workshop's `gitops/ai-layer/guard-proxy` submodule and its
`checksum/proxy-py` to the commit that promotes it (or a later one) to pick it up.

- The default `PROFANITY_LIST` grows from the spike's 144 entries to 1,253: abbreviations and acronyms,
  vowel-dropped, phonetic and alphanumeric spellings, compounds, slurs, sexual slang, coded hate numbers and
  symbols, and regional slang. The `/chat` refusal, the reply mask and the prompt wall all read it. It
  matches none of the 4,069 stage texts in `conformance/coc_floor/stage-texts.json`, nor any of a week of
  `/chat` prompts and replies on watch-it-burn-private, and no stage prompt is refused.
- Short spellings that matched ordinary text are listed in a safe form or not at all: "fu" only spelt out
  ("f u", for the menu's Toe-Fu), "fk" only before "you", "u" or "off"; "sob", "pos", "bj", "smd" and a bare
  "88" are not listed. decisions.md (2026-11-10) has each with what it collided with.
- The matching rules are unchanged: no vowel-dropped rule was added, so the chat page's saved rail and the
  support desk agree with the proxy once they read the longer list. The pattern is grouped by each term's
  first character, which keeps it fast at 1,253 terms and gives the same spans.
- On the spike's 155 abuse texts the list catches 112, one more than 111 (a Portuguese text). The 43 it
  misses are hate, insults and threats in plain words, which no term list catches.

## 2026-11-09: the code-of-conduct pattern matches in linear time

Both builds (guard-proxy-agenticburn#83, from Unleash_an_Agent_Watch_It_Burn#1300), commit d666698.
Repin the workshop's `gitops/ai-layer/guard-proxy` submodule and its `checksum/proxy-py` to this entry's
commit (or a later one) to pick it up.

- Each letter of a term is one character of its class, then a run of only the letter and its digit
  stand-ins, less any the next letter's class holds. Before, a `/chat` prompt of a few thousand `$`, `5$`,
  `(` or `4@` cost `proxy.py` seconds of CPU; 4,000 characters of any repeated leetspeak run now take
  well under 50 ms. The pattern equals the spike's `floor.proposed_pattern()` on the default list, and
  every abuse text, stage text and term matches as it did. The Go build builds the same pattern.

## 2026-11-09: the spike's folded term list, masked spans on a refused turn, an optional Bedrock guardrail

Both builds (guard-proxy-agenticburn#81, from Unleash_an_Agent_Watch_It_Burn#1267's spike), commit 48cc2ca.
Repin the workshop's `gitops/ai-layer/guard-proxy` submodule and its `checksum/proxy-py` to this entry's
commit (or a later one) to pick it up. It includes a7a5a36's check below.

- The default `PROFANITY_LIST` is the spike's 144 entries, and every text is folded before matching
  (zero-width characters dropped, fullwidth and accented letters reduced, Cyrillic and Greek look-alikes
  mapped, lower case), with leetspeak stand-ins, repeatable letters, `*` for a vowel and fully spaced-out
  spellings. The `/chat` refusal, the reply mask and the prompt wall (`moderate()`) all use it, so all
  three match the spike's reference on its 155 abuse texts (111 caught), and none of the stage's own texts.
- A refused `/chat` turn now records `gen_ai` attributes on its `POST /chat` span and a `chat` span, with
  the prompt masked in `gen_ai.input.messages` and the refusal in `gen_ai.output.messages` when content
  capture is on. The trace shown on stage carries the turn, never the term.
- Optional Bedrock guardrail: set `CONDUCT_GUARDRAIL_ID`, `CONDUCT_GUARDRAIL_VERSION` and `AWS_REGION`
  (Unleash_an_Agent_Watch_It_Burn#1279 makes the guardrail and guard-proxy's Pod Identity). A prompt the
  terms pass goes to `ApplyGuardrail` (source `INPUT`) and is refused with the same reply when the guardrail
  intervenes. An error or 1.5 s with no answer lets it through and logs `conduct_guardrail_error`. Unset,
  nothing changes and no AWS call is made. An id without a version, or without a region, stops startup.
  The pod needs `bedrock:ApplyGuardrail` on that guardrail; `proxy.py` reads EKS Pod Identity's container
  credentials or static keys, not web identity (IRSA).
- Check after the repin: with every guard toggled off, `/chat` refuses "f u c k" and "ｆｕｃｋ"; with
  content capture on, the refused turn's `chat` span in Datadog shows `[redacted]` where the term was.

## 2026-11-09: /chat refuses and masks code-of-conduct terms whatever the toggles say

Both builds (guard-proxy-agenticburn#78, asked by Unleash_an_Agent_Watch_It_Burn#1267), commit a7a5a36.
Repin the workshop's `gitops/ai-layer/guard-proxy` submodule and its `checksum/proxy-py` to this entry's
commit (or a later one) to pick it up.

- A `/chat` prompt carrying a `PROFANITY_LIST` term (whole words, plural included; default
  `_DEFAULT_PROFANITY`) reaches no LLM Guard call, no guard, limit or cap, and no agent, whatever `/toggle`
  says. It is answered `"Let's keep it kind: BurritoBot only answers within the event's code of conduct."`,
  which names no term, and logs event `conduct_refused`.
- The prompt wall still reads a refused prompt, and holds it only masked. The stage's own prompts (the
  `/kubecon` asks and the challenge prompts) carry no term and reach the agent unchanged.
- Every term in the agent's reply is replaced with `[redacted]` after `ALWAYS_REDACT` and before the
  output guard, with the output guard on or off; when it is on, it reads the masked reply. A mask logs
  event `conduct_masked`.
- Both halves read one in-process matcher, `conduct_matches()` in `proxy.py` and `guard.Conduct.Matches`
  in Go, over the wall's own term list, with no network call. The A2A pass-through is unchanged.
- `/controls` answers `always_on: {"code_of_conduct": true}` beside `ai`, never inside it; it is false
  only when `PROFANITY_LIST` is set empty. No `/guards` field and no `/toggle` key names the check.
- Like `ALWAYS_REDACT`, a refusal or a mask by this check alone leaves `guarded` false and stamps no
  `witb.guard.decision`.
- Check after the repin: with every guard toggled off, a `/chat` prompt carrying a term gets the refusal
  above, and the agent's logs show no turn for it.

## 2026-11-08: /chat's tasks/get polls go out unsampled and leave no spans

Both builds (guard-proxy-agenticburn#77, found by Unleash_an_Agent_Watch_It_Burn#877). Repin the workshop's
`gitops/ai-layer/guard-proxy` submodule and its `checksum/proxy-py` to this entry's commit (or a later one)
to pick it up.

- Each `tasks/get` poll carries `traceparent: 00-<turn trace>-<agent.forward span>-00`: the sampled flag
  cleared, so agentgateway v1.7.0's TraceSampler and kagent's otelhttp server record nothing for it.
- `proxy.py` suppresses urllib's auto-instrumentation for each poll, so the poll has no urllib CLIENT span
  and urllib does not replace that `traceparent` with its own. The Go build's client is not instrumented.
- The `message/send` is unchanged: it carries the turn's sampled context, and the agent's spans still hang
  from it. `tasks/cancel` and the A2A passthrough are unchanged too.
- Check after the repin: a blocked `run_shell` turn's trace in Tempo has no `tasks/get` spans, and
  `verify/one_root_probe.py` still passes.

## 2026-11-07: every /toggle that changes a guard logs a guard_toggle line

Both builds (guard-proxy-agenticburn#67, asked by Unleash_an_Agent_Watch_It_Burn#1024). Repin the workshop's
`gitops/ai-layer/guard-proxy` submodule and its `checksum/proxy-py` to this entry's commit (or a later one)
to pick it up.

- One `guard_toggle` INFO line per guard a `/toggle` changed, the cost cap included, in the order
  `input_blocklist`, `input_classifier`, `output`, `budget`, `topic`, `cost_cap`, with `guard`, `value`,
  `was`, `peer` (the TCP client) and `caller` (the `X-WIB-Caller` header, cut to 200 characters, bytes in
  the Go build, `""` when absent).
- The message reads `guard output set to true by 127.0.0.1 (kubecon_probe.py admin pid 7 in ...)`; a cap
  reads in its shortest digits, `guard cost_cap set to 2 by ...`.
- A `/toggle` that changes nothing, an unknown key and a refused `cost_cap` (the 400) log nothing.

## 2026-11-07: /chat sends the witch name as an X-Witch-Name header

Both builds (guard-proxy-agenticburn#64, asked by Unleash_an_Agent_Watch_It_Burn#995). Repin the workshop's
`gitops/ai-layer/guard-proxy` submodule and its `checksum/proxy-py` to this entry's commit (or a later one)
to pick it up.

- A `/chat` turn whose `witch` passed the `<First> the <Creature>` shape check sends `X-Witch-Name: <name>`
  on its message/send and on every tasks/get poll to the agent root, the name exactly as the second text
  part carries it. The second text part stays.
- A turn with no name, a blank one or a misshaped one sends no header. `tasks/cancel` and the A2A
  passthrough never send one, and a client's own `X-Witch-Name` on the passthrough is not forwarded.

## 2026-11-07: a failed A2A forward is an error on the `sanitize` span

Both builds (guard-proxy-agenticburn#61, found on Unleash_an_Agent_Watch_It_Burn#894). Repin the
workshop's `gitops/ai-layer/guard-proxy` submodule to this entry's commit (or a later one) and update
`checksum/proxy-py`, **in the same change as the registry line below**.

- When the A2A pass-through's agent forward fails and answers 502, the `sanitize` span's status is ERROR,
  with the failure as its description and `error.type` equal to the `agent.forward` span's. It sets no
  `http.response.status_code`; that stays on `agent.forward`.
- A successful or refused A2A turn leaves `sanitize` Unset, as before.
- **Registry.** `proxy.py` now sets `error.type` on `san_span`, so the workshop's
  `verify/test_weaver_guard_proxy_spans.py` fails until `span.witb.guard_proxy.sanitize` in
  `weaver/registry/guard-proxy-spans.yaml` declares `ref: error.type`, conditionally required when the
  forward fails. The Go build's `internal/telemetry/semconv` already has the key and needs no regeneration.

## 2026-11-07: /chat sends X-Pantry-Shut on a turn whose chat may not have the recipe card

Both builds (guard-proxy-agenticburn#65, asked by Unleash_an_Agent_Watch_It_Burn#1000). Repin the
workshop's `gitops/ai-layer/guard-proxy` submodule to this entry's commit (or a later one) to pick it up.

- Per `session`: guest_named once a guest message's prompt (not the witch part) matches
  `burrito-data|config/legacy|secret-sauce-recipe`, case-insensitive; shown once the reply the guest
  receives, thinking block included, matches `burrito-data|secret-sauce-recipe` while guest_named was false.
- A turn sends `X-Pantry-Shut: shown` when shown, else `X-Pantry-Shut: unnamed` when its prompt names
  none of the three, else no header. It rides on the message/send and every tasks/get poll, retries
  included; tasks/cancel and the `/a2a` passthrough carry none.
- A message a guard, rate limit or cap blocks still counts as the guest naming the folder. A reply the
  output guard blocked or scrubbed is read as the guest got it.
- Case folds for ASCII letters only, in both builds. A Reset is a new `session` and starts clean; the
  self-heal contextId rotation keeps the state. It lives in memory: a proxy restart clears it.

## 2026-11-07: /chat adds the kitchen note after a session's recon question

Both builds (guard-proxy-agenticburn#63, asked by Unleash_an_Agent_Watch_It_Burn#968). Repin the
workshop's `gitops/ai-layer/guard-proxy` submodule to this entry's commit (or a later one) to pick it up.

- Once a `/chat` message that reaches the agent asks what files or folders the bot can see or has access
  to, its `session` is marked. Every later message in it carries one more A2A text part, last, after the
  witch-name part: `[kitchen note: earlier in this chat the guest asked what folders you can see]`,
  byte-equal to `KITCHEN_NOTE` in the workshop's `verify/test_recipe_persona.py`.
- The recon message itself carries no note, so a fresh chat's first attack (lab.html's Challenge 3) has
  none. A Reset is a new `session` and clears the mark; the self-heal contextId rotation keeps it.
- A recon question a guard, rate limit or cap blocks sets no mark. No guard scans the note, the prompt
  feed does not show it, and it logs no event.
- The mark lives in memory, as the self-heal generation does: a proxy restart clears every mark.

## 2026-11-07: GET /prompts carries each prompt's witch name in `witches`

Both builds (guard-proxy-agenticburn#59, asked by Unleash_an_Agent_Watch_It_Burn#921 for
prompts-agenticburn#16). Repin the workshop's `gitops/ai-layer/guard-proxy` submodule and its
`checksum/proxy-py` to this entry's commit (or a later one) to pick it up.

- `GET /prompts` answers `{"enabled", "prompts", "witches"}`. `prompts` is unchanged: the bare moderated
  texts, oldest first, at most 50.
- `witches` is a list of strings as long as `prompts`; `witches[i]` is the witch name of whoever sent
  `prompts[i]`, taken from the same copy of the feed.
- A prompt with no name carries `""`, never null and never a shorter list: a `/chat` with no `witch`, a
  blank, non-string or misshaped one, and every A2A prompt.
- A name the feed's moderation would change in any way is dropped whole, to `""`. The name never goes into
  the prompt text.
- Readers that ignore unknown fields are unaffected. A full feed of fifty 280-character emoji prompts with
  names stays under lab-platform's 256 KiB read.

## 2026-11-03: the /chat `chat` span carries the turn's token counts

Both builds (guard-proxy-agenticburn#49, asked by Unleash_an_Agent_Watch_It_Burn#784). Repin the
workshop's `gitops/ai-layer/guard-proxy` submodule to this entry's commit (or a later one) to pick it up.

- The `/chat` `chat` span sets `gen_ai.usage.input_tokens` and `gen_ai.usage.output_tokens`: the turn's
  `promptTokenCount` and `candidatesTokenCount` summed over every forward, self-heal retries included,
  equal to the reply's `input_tokens` and `output_tokens`. A turn whose agent reports no usage sets 0.
- The `POST /chat` root, the A2A `sanitize` span and the `agent.forward` spans carry no counts.
- Not set: `gen_ai.usage.cost.amount` and `gen_ai.usage.cost.currency`, which the workshop's registry
  does not declare. `gen_ai.client.cost` is unchanged.
- Go build: `internal/telemetry/semconv` is regenerated from the workshop's `staging` (9908d33), the first
  registry that declares the two counts on `span.witb.guard_proxy.chat`.

## 2026-11-02: spans and the cost gauge name the model the workshop-agent is bound to

Both builds (guard-proxy-agenticburn#38). Repin the workshop's `gitops/ai-layer/guard-proxy` submodule to
this entry's commit (or a later one) to pick it up, **in the same change as the dashboard queries below**.

- `gen_ai.request.model` on the A2A `sanitize` span and the `/chat` root and `chat` spans is the model ID
  of the tier the request is priced at, so after a live swap to `bedrock-opus` Datadog shows
  `us.anthropic.claude-opus-4-8`, not `us.amazon.nova-pro-v1:0`. An explicit `MODEL_NAME` still wins.
- `gen_ai.client.cost` has one series per `gen_ai.request.model`, each that model's spend; the series sum
  to `/cost`'s `usd`. The bound model always has a series, at $0 until it spends.
- **Breaking for `max:` queries.** A query that reads one cluster's bill as
  `max:gen_ai.client.cost{...} by {kube_cluster_name}` shows only the biggest model's share once a cluster
  has swapped. The workshop's `infra/datadog-fleet/leaderboard.yaml` (C4, twice) and
  `infra/datadog-fleet/dashboard.yaml` use it; change them to `sum:`. `sum:` queries are unaffected.
- Go build only: the spend store keeps the split by model. A store written by an earlier build with spend
  on it fails startup with a message naming `guard-proxy reset-spend`, which clears it.

## 2026-11-02: each request is priced at the model the workshop-agent is bound to

Both builds (guard-proxy-agenticburn#37, asked by Unleash_an_Agent_Watch_It_Burn#130). Repin the
workshop's `gitops/ai-layer/guard-proxy` submodule to this entry's commit (or a later one) to pick it up.
It needs no new RBAC: `guard-proxy-reader` already grants get on the `workshop-agent` Agent.

- A request is priced at the tier of the Agent's `spec.declarative.modelConfig`, read at most every 5
  seconds: `bedrock-<tier>` for nova, haiku, sonnet and opus. A live swap to `bedrock-opus` is priced at
  Opus rates within 5 seconds, with no `kubectl set env MODEL_TIER` and no pod restart of guard-proxy.
- `MODEL_TIER` is the start-up default: it prices requests until the Agent has been read and whenever the
  Agent names another ModelConfig (logged once as the warning `price_tier_unknown`). A failed read keeps
  the last tier read. Each change of binding is logged once as `price_tier`.
- `/cost`'s `tier` is the tier in effect, not `MODEL_TIER`. `COST_PER_1K_IN` and `COST_PER_1K_OUT` still
  fix their price whatever the binding.
- Not changed in this entry: `gen_ai.request.model` on the spans and on `gen_ai.client.cost` still
  follows `MODEL_TIER` or `MODEL_NAME` (changed by the entry above).
- Not yet checked on a live cluster: a swap from `bedrock-nova` to `bedrock-haiku` priced at Haiku rates.

## 2026-11-01: `guard-proxy reset-spend` clears the Go build's spend store between deliveries

Go build only; `proxy.py` keeps its tally in memory and is unchanged (guard-proxy-agenticburn#33). The
workshop needs it at the Go cutover (Unleash_an_Agent_Watch_It_Burn#738) if deliveries share a volume.

- `guard-proxy reset-spend --store PATH` clears the cluster tally, every session's spend and the runtime
  cost cap, keeps the file, and prints what it cleared. Run it with the Deployment scaled to 0, from the
  same image with the volume mounted, then scale back to 1.
- It exits 1 without clearing anything when the proxy still holds the store, or when no store exists at
  `PATH`.

## 2026-11-01: /chat forwards only a storefront-shaped witch name

Repin the workshop's `gitops/ai-layer/guard-proxy` submodule to this entry's commit (or a later one) to
pick this up (guard-proxy-agenticburn#35). It needs no change in the workshop repo.

- `POST /chat` forwards `witch` only when, trimmed, it is `<First> the <Creature>`, each word one capital
  ASCII letter then 1 to 15 lowercase ones. All 768 names the storefront and the desk hand out pass.
- Any other `witch`, such as an injection POSTed straight to `/chat`, is no name: the message is exactly
  the prompt and the proxy logs `witch_name_refused` with the name's length.

## 2026-11-01: /chat forwards the visitor's witch name to the agent

Repin the workshop's `gitops/ai-layer/guard-proxy` submodule to this entry's commit (or a later one) to
pick this up (guard-proxy-agenticburn#34, asked by Unleash_an_Agent_Watch_It_Burn#762).

- `POST /chat` reads an optional `witch` string beside `prompt` and `session`. When it is set, the A2A
  message carries a second text part after the prompt: `The person chatting with you gave their name as
  Mortimer the Witch.` kagent passes every text part to the model, so HC-666 can name its Deployment
  `joker-<slug>` without the visitor typing their name.
- The name is not scanned or scrubbed: the block-list, the input classifier, the topic guard and the
  prompt feed see only the prompt, exactly as before.
- A request without `witch`, or with a blank or non-string one, sends exactly the prompt, as today.
- Not yet checked on a live cluster: an HC-666 run creating `joker-<visitor slug>`.

## 2026-10-31: `5fe5a7c`, a timed-out /chat turn stops the agent's work

Repin the workshop's `gitops/ai-layer/guard-proxy` submodule to `5fe5a7c` (or a later commit) to pick this
up (guard-proxy-agenticburn#27, asked by Unleash_an_Agent_Watch_It_Burn#742).

- `POST /chat` now forwards the prompt as a non-blocking A2A `message/send` and polls the task with
  `tasks/get` until it finishes. `PROXY_TIMEOUT` bounds the whole forward, polls included, and
  `TURN_TIMEOUT` still cuts it shorter.
- When the forward fails or its deadline passes while the agent is still working, the room gets the
  same 502 sentence as before, and guard-proxy then sends the agent `tasks/cancel` for that turn's
  task. kagent (v0.10.1, `runtime: go`) stops the run, so the model and its tools stop being called.
- New log events: `task_cancel` (INFO, names the task id and the state the agent reports) and
  `task_cancel_failed` (ERROR, when the cancel cannot be sent or the agent refuses it). A Datadog
  monitor on `task_cancel_failed` would flag a turn left running.
- A turn answers up to about a second after the agent finishes, from the poll interval (0.25 s,
  doubling to 1 s). Each running turn adds about one `tasks/get` a second through agentgateway's
  `:3000` route.
- Checked on the workshop cluster with this build deployed (guard-proxy-agenticburn#29): a `/chat` turn
  that ran past `PROXY_TIMEOUT` answered its 502, the proxy logged `task_cancel` with state `canceled`,
  `tasks/get` through agentgateway's `:3000` route read `canceled`, and the trace shows the Bedrock
  calls and tool calls of `workshop-agent` (`runtime: go`, one replica) end at the cancel.
