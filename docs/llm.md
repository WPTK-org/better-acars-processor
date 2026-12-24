# The LLM filter and annotator

Setup by service: [AI provider setup](ai-providers.md).

A language model can do two jobs in a step. Both are off until you configure
them.

- `Filter.LLM` keeps the messages that match what you describe. It runs after
  `Filter.Builtin` and `Filter.Geofence`, so cheap filters spare the model most
  of the traffic. `Filter.Cooldown` runs after it and counts only what it keeps.
  A message the cooldown would drop anyway is not sent to the model.
- `Annotate.LLM` explains, translates, extracts or scores a message. It runs
  after the other annotators.

Any service with the OpenAI `/chat/completions` API and structured replies
(`response_format` with `json_schema`) works, as does Anthropic's Messages API,
and [`Provider`](#providers) names
the services that need something of their own. A model can be wrong, can invent
facts and can be talked round by the text of a message. Read its answers next to
the message, and do not rely on them for anything that matters.

```yaml
Steps:
  - Filter:
      Builtin: {HasText: true, DictionaryPhraseLengthMinimum: 3}
      LLM:
        URL: http://127.0.0.1:11434/v1
        Model: qwen3:8b
        UserPrompt: Is a person writing about a problem on board?
        Shadow: true # log the verdicts, filter nothing
    Annotate:
      LLM:
        URL: http://127.0.0.1:11434/v1
        Model: qwen3:8b
        UserPrompt: Rate from 1 to 100 how unusual this message is.
    Send:
      Discord:
        URL: ${DISCORD_WEBHOOK}
        MessageGoTemplate: |
          {{ index . "ACARSProcessor.MessageText" | default "(no text)" }}
          {{ index . "ACARSProcessor.LLMSummary" | default "" }}
```

With each message the model gets its text, its label, what that label is for, and
what the program's [decoders](configuration.md#decoding) read in it. Nothing that
was looked up elsewhere is sent.

## Which model

Start with a small, fast model such as Claude Haiku or its equivalent from other
providers. These jobs are short. For about 20 times the price, a larger model
gave nearly the same verdicts and filled a few more of the extracted fields.

One test, in December 2026: 300 real messages, of which 266 reached the model (the
rest are automatic acknowledgements the program drops first). The filter was asked
to keep what a person wrote or would care to read and to drop routine reports and
position pings, and its verdicts were compared with an answer key built by a
larger model.

| Model tested | Verdicts that matched | Typical time, filter / annotator | Per 1,000 messages sent to the model, both jobs |
|---|---|---|---|
| Claude Haiku 5.5 | 98.1% | 1 s / 4 s | $0.58 |
| Claude Sonnet 5.6 | 98.9% | 1 s / 4 s | $11.50 |
| `qwen3:4b` under Ollama, on three cores of a 4-core desktop CPU, no GPU (older test, see below) | 88.0% | 10 s / 51 s | nothing |

Equivalent models from other providers are expected to do as well, but were not
measured. Prices are those of December 2026. The local model kept many routine
reports (29 of the 165 it should have dropped) and left most extracted fields
empty. On hardware like that it also needs a `Timeout` far above the default 10
seconds, and it cannot keep up with a busy receiver. A larger local model or a GPU
was not tried.

The Claude rows were measured again after the model began to be told what a label
is for and what the decoders read, which made its requests about a third longer.
The local model was not: its row is from before that.

## Trying it on saved traffic

```bash
better-acars-processor -c config.yaml -replay saved.jsonl -dry-run
```

This asks the model about the saved messages and prints each verdict and field
beside the message. Nothing is sent to a receiver and no other service is asked.
Without `-dry-run` a replay asks no model. The daily limits apply to each replay
on its own, so raise them for a large file. Live, `-dry-run` or `Shadow: true`
logs the answers.

## Testing from the web page

The web interface's server has the same check as `-llm-test`, one model at a
time. It reads the config file as saved, so save a change before you test it,
and a config with problems is not tested. You pick the module by its step; the
address, model and key are always the file's. A test gives up after the
block's `Timeout` (10 seconds when unset) and never later than 60 seconds. One
test runs at a time, and each login may start one every 10 seconds. It sends a
made-up message and does not count against the daily limits.

A failed test says why in one plain sentence: the program cannot reach the
address, the service refused the key or the sign-in, it does not know the model,
it did not answer in time, the program is not signed in, the program does not
send to that address (a private address that is not allowed), or message text
may not leave this machine until the step allows it. The program's own line is
shown under it.

[Signing in](ai-signin.md#from-the-web-page) works from there too.

## What you get

The filter asks for `interesting` (true or false), `score` (0 to 100),
`category` and `reason`. It keeps a message when `interesting` is true, and the
log names the score, category and reason.

A message with no text, or only blank space, is dropped without asking the model,
as in 1.x. `Shadow: true` keeps it.

The annotator adds these fields, each also under `ACARSProcessor.`:

| Field | Holds |
| --- | --- |
| `LLMModelFeedbackText` | The model's comment on what it did |
| `LLMProcessedNumber` | The number your prompt asked for, 1 to 100, or 0 |
| `LLMProcessedText` | The text your prompt asked for |
| `LLMYesNoQuestionAnswer` | The answer to your yes or no question |
| `LLMSummary` | One line |
| `LLMExplanation` | The message in plain words |
| `LLMTranslation` | The message in English, if it was not |
| `LLMExtracted.Origin`, `.Destination`, `.Runway`, `.Gate`, `.EstimatedArrival` | Present only when the model reports one that passes the check below |

A model can put machine data in the extracted fields, so each value is kept
only if it has the right shape and the message states it: a runway from 01 to 36
with an optional L, R or C, a short gate name such as `B12`, or a time as `HHMM`
or `HH:MM`. A part of a longer word does not count. The usual prefixes do
(`RW27L`, `GTB7`, `ETA1830Z`, `EON1201`).

A value that the program's own [decoders](configuration.md#decoding) read in the
message is kept too, as they know which field of a report is the destination,
the runway to land on or the arrival time.

Otherwise an origin or destination is kept only where the message says which end
it is: after `DA` or `AA` in a flight plan, after words such as `ORIGIN`, `FROM`
or `DEST`, after `DIVERTING TO`, after `/AD`, `/DS` or a leading `OS`, or as the
route pair of an automatic report, in its first three lines (`KATLKDAB`,
`KATLKDAB215` or `,KATL,KDAB,`, or `KATL KDAB` and `KATL/KDAB` as the common
headers write them, such as `TRP KATL KDAB 8 8` or `0535/20 KATL/KDAB .N123`;
both codes, in that order). A lone airport in a message header or address, a
ground station or a possible diversion is left out: it need not be an end of
this flight. A time with seconds counts only where a decoder read it as the
arrival, since elsewhere it looks like a day and time.
The check cannot tell whether the value means what the
field says.

A later step can filter on the number with `Filter.Builtin`'s
`LLMProcessedNumberAbove` and `LLMProcessedNumberBelow`. To them 0 is no number,
like a missing one: the message goes on unless `Filter.Builtin`'s
`FilterOnFailure` is set.

A reply is used only if it is exactly the JSON object asked for. In its texts
`@` becomes `＠`, `<` becomes `‹` and `://` becomes `: //`, so that a message
cannot make the model mention anyone or write a link that starts with `https://`
or another scheme. Nothing else in a link is changed: a bare address such as
`www.example.com` stays as it is, and some receivers make it a link. These fields
can repeat the message's text, names included, so treat them like the text itself
on a `Public` receiver.

## When there is no answer

A model that is slow, down, or over a limit does not hold up the pipeline. The
message goes on without AI: the filter keeps it unless `FilterOnFailure` is set,
and the annotator adds nothing.

- `Timeout` (10 seconds) is the longest one call waits for its answer, the wait
  for a turn included.
- A live message that has already waited longer than `Timeout` since it arrived,
  in the queue or on earlier steps, is not sent to the model, so a backlog
  clears at full speed. That includes one kept in the database because the
  queue was full.
- A message saved by an earlier run (a failed send, a stop, a restart with a
  backlog) is asked about however old it is, as is each message of a replay.
  After a restart the saved ones come first, one after another, so new messages
  behind a long backlog can wait past `Timeout` and go on without the model.
- `ACARSProcessorSettings.LLM.MaxConcurrentCalls` (1) is how many calls run at
  once.
- A request the service was too busy for (429, 502, 503, 529) or whose
  connection failed is sent again, twice at most, within the same `Timeout` and
  after the wait the service asks for. A timeout is not tried again. Each request
  sent counts against the daily limits.
- After 5 failed calls in a row, a model is asked at most once a minute until it
  answers, with one request and no retry. A cut-off reply, a refusal by the model or its content filter, and a
  refused request (400, 413, 422) are not counted,
  as a message's own content can cause it. It is logged, so check the log for a
  400 that a setting causes.
- A service that answers with `Retry-After` is not asked again before then.
- The same question about the same text is answered from memory.

## Daily limits

```yaml
ACARSProcessorSettings:
  Database:
    Enabled: true
  LLM:
    DailyRequestLimit: 5000
    DailyTokenLimit: 2000000
```

2,000,000 tokens, the default, is about 600 messages with both a filter and an
annotator, or 1,900 with a filter alone. With both, 1,000 messages cost about
$0.60 on Claude Haiku 5.5 and $11.50 on Claude Sonnet 5.6 (measured on real traffic
in December 2026, at the prices then); a model on your own machine costs nothing.
The default of 5,000 requests a day is high enough that the tokens run out first.

Both limits cover all LLM filters and annotators together, per day in your
`Timezone`. 0 means none: no model is asked. The count is kept in the database
(SQLite or MariaDB). **With `Database.Enabled: false` it is in memory and starts
again at every start.**
Before a call, the most it could use is counted, and replaced afterwards by what
the service reports, so calls in progress cannot pass a limit. A call the service
answers with an error counts as a request and no tokens. One that times out keeps
what was counted. One that gets no connection to the service, as when the model
is off or its certificate is refused, is not counted.

## Where the message text goes

Without `MessageTextLeavesThisMachine: true`, only loopback and private network
addresses are connected to, whatever a name resolves to, without any HTTP proxy
and without following redirects. Setting it accepts that message text, which can
name people, is sent to that service. Ollama's `-cloud` models need it too: they
run on Ollama's servers. A server of your own that passes requests on elsewhere
cannot be detected.

## Ollama

Keep Ollama listening on `127.0.0.1` (its default): it has no login. In Docker
Compose, reach it by its service name on the compose network and publish no
port.

Two settings are Ollama's own, not part of the shared API, so set them there:

- `OLLAMA_KEEP_ALIVE`, an environment variable of the Ollama server, such as
  `24h`, keeps the model loaded. A model that has to load first often misses the
  `Timeout`.
- The context size, with a Modelfile. Then use the new name as `Model`:

  ```text
  FROM qwen3:8b
  PARAMETER num_ctx 8192
  ```

  ```bash
  ollama create acars -f Modelfile
  ```

## Providers

`Provider` says who serves the model, so that each service is sent what it
takes. Leave it unset for Ollama or any other OpenAI-compatible service, with its
address in `URL`.

```yaml
      LLM:
        Provider: openai
        Model: MODEL-NAME
        APIKey: ${OPENAI_API_KEY}
        MessageTextLeavesThisMachine: true
        UserPrompt: Is a person writing about a problem on board?
```

**Do not use `openclaw` if you can ask the model server behind it.** Radio text
is untrusted and anyone can transmit it, it could trick an agent that has tools,
and OpenClaw's endpoint gives operator-level control.
[docs/ai-openclaw.md](ai-openclaw.md) shows how to find the model server in
OpenClaw's config and point the program at it.

A hosted service needs `MessageTextLeavesThisMachine: true` and a key. A `URL`
you set is used in place of the provider's own. These notes come from the
services' documentation and, except `openclaw`, have not been tried against the
services; a refused request is logged with a hint.

| `Provider` | Service | `URL` when unset | What differs |
| --- | --- | --- | --- |
| (unset) | Ollama and other compatible services | required | Nothing |
| `openai` | [OpenAI](https://developers.openai.com/api/docs/guides/reasoning) | `https://api.openai.com/v1` | Reasoning models need `Temperature: -1`, and `ReasoningEffort: low` if `none` is refused |
| `azure` | [Azure OpenAI and Foundry](ai-azure.md) | `URL` or `Azure.ResourceName` | `Model` is the deployment's name. The key goes in the `api-key` header, or sign in with Entra ID. Reasoning models as for `openai`. [Claude models](ai-azure.md#claude-models) use the Messages API |
| `vertex` | [Google Vertex AI](ai-google.md) | built from `Google.Project` and `Google.Location` | Signs in with Google credentials. [Claude models](ai-google.md#claude-models) use the Messages API |
| `gemini` | [Gemini API](https://ai.google.dev/gemini-api/docs/openai) | `https://generativelanguage.googleapis.com/v1beta/openai` | See [Google Cloud](ai-google.md); `Auth: adc` signs in with Google credentials |
| `bedrock` | [Amazon Bedrock](ai-aws.md) | made from `AWS.Region` | Bedrock API key or AWS credentials; chat completions or Converse by model. See [ai-aws.md](ai-aws.md) |
| `anthropic` | [Anthropic](ai-anthropic-openai.md#anthropics-api) | `https://api.anthropic.com/v1` | Speaks the Messages API. No `temperature` is sent. Allow for thinking with a larger `MaxOutputTokens` and `Timeout` |
| `openrouter` | OpenRouter | `https://openrouter.ai/api/v1` | Asks only hosts that take everything sent. If none does, try `ReasoningEffort: omit` |
| `xai` | [xAI](https://docs.grok.com/developers/quickstart) | `https://api.grok.com/v1` | No `reasoning_effort` unless you set it |
| `meta` | [Meta](https://dev.meta.ai/docs) | `https://api.meta.ai/v1` | No `reasoning_effort` unless you set it, and `none` is never sent |
| `deepseek` | DeepSeek | `https://api.deepseek.com` | It takes no schema, so the schema is put in the instructions. `max_tokens` is sent |
| `openclaw` | [OpenClaw](ai-openclaw.md) (**not recommended**) | `http://127.0.0.1:18789/v1` | `Model` is an agent. The schema is also put in the instructions. No `reasoning_effort` |

For `azure`, see [Azure OpenAI and Microsoft Foundry](ai-azure.md), for `vertex`
and `gemini` [Google Cloud](ai-google.md), and for `bedrock`
[Amazon Bedrock](ai-aws.md). `openrouter`, `gemini` and `openai` (with a ChatGPT
plan) can also [sign in through a browser](ai-signin.md).

## Keys and token files

```yaml
      LLM:
        APIKey: file:secrets/model-key # read once, at start
        # or:
        APIKeyFile: secrets/model-key  # read for every request
```

Use `APIKeyFile` for a key or a short-lived token that another program replaces:
the new one is used without a restart. The file holds the key on one line. A
relative path starts at the config file's folder. The key is plain ASCII text; a
UTF-8 byte order mark is skipped. If the service refuses a key (401 or 403) and
the file has changed, the request is sent once more.

`Auth` says how to sign in ([`signin`](ai-signin.md) is for a browser sign-in). Unset sends the key if there is one. `apikey`
requires one, `tokenfile` sends what `APIKeyFile` holds as a bearer token (this
differs only for `azure`, whose keys go in their own header), and `none` sends
nothing. The `azure-` values sign in to [Microsoft Entra ID](ai-azure.md).

Anthropic and OpenAI also take sign-ins without a lasting key: workload identity
federation, and for Anthropic the `ant` CLI. See [Signing in to Anthropic and
OpenAI](ai-anthropic-openai.md).

## Reasoning models

Thinking is slow and costs tokens, so `reasoning_effort: none` is sent unless
`ReasoningEffort` says otherwise (except to `anthropic`, `xai` and `meta`; for
`bedrock` see [its table](ai-aws.md#reasoningeffort-and-temperature)), and
`<think>` and `<reasoning>` blocks are removed before a reply is read. A model that cannot stop
thinking needs a larger `Timeout`.

## Redaction and public receivers

[Redaction](configuration.md#redaction) removes every field a model wrote, under
both names, so a redacted post carries no summary or extracted value. A model
asked in a step after a redacting one is sent only the masked text, and what it
adds is not sent to a `Public` receiver unless that step or a later one redacts
again, or the receiver sets `AllowUnredactedPublic: true`.

With `SkipRemainingFilters`, a message kept without a verdict does not skip the
later filters.

## Prompts and privacy

The built-in instructions are [prompts/filter.md](../prompts/filter.md) and
[prompts/annotate.md](../prompts/annotate.md), which `SystemPrompt` replaces.
[prompts/filter_reply.md](../prompts/filter_reply.md) and
[prompts/annotate_reply.md](../prompts/annotate_reply.md) are always added after
your `UserPrompt`. The message is sent separately, as data.

Requests and replies are not logged.
`ACARSProcessorSettings.LLM.LogPrompts: true` logs them, message text included,
in a replay too.
