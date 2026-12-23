# The LLM filter and annotator

A language model can do two jobs in a step. Both are off until you configure
them.

- `Filter.LLM` keeps the messages that match what you describe. It runs after
  `Filter.Builtin` and `Filter.Geofence`, so cheap filters spare the model most
  of the traffic. `Filter.Cooldown` runs after it and counts only what it keeps.
  A message the cooldown would drop anyway is not sent to the model.
- `Annotate.LLM` explains, translates, extracts or scores a message. It runs
  after the other annotators.

Any service with the OpenAI `/chat/completions` API and structured replies
(`response_format` with `json_schema`) works. A model can be wrong, can invent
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

## Trying it on saved traffic

```bash
better-acars-processor -c config.yaml -replay saved.jsonl -dry-run
```

This asks the model about the saved messages and prints each verdict and field
beside the message. Nothing is sent to a receiver and no other service is asked.
Without `-dry-run` a replay asks no model. The daily limits apply to each replay
on its own, so raise them for a large file. Live, `-dry-run` or `Shadow: true`
logs the answers.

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

An origin or destination is kept only where the message says which end it is:
after `DA` or `AA` in a flight plan, after words such as `ORIGIN`, `FROM` or
`DEST`, after `DIVERTING TO`, in the destination field of a `POSN` position
report or a `PRG/.../DT` progress report, or as the route pair of an automatic
report, in its first three lines (`KATLKDAB`, `KATLKDAB215` or `,KATL,KDAB,`,
both codes, in that order).
A lone airport in a message header or address, a ground station, a header that
only spaces or slashes two codes apart, or a possible diversion is left out: it
need not be an end of this flight. A time with seconds counts only in the arrival
field of those two reports, since elsewhere it looks like a day and time.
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
- After 5 failed calls in a row, a model is asked at most once a minute until it
  answers. A cut-off reply or a refused request (400, 413, 422) is not counted,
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

2,000,000 tokens, the default, is about 750 messages with both a filter and an
annotator, or 2,500 with a filter alone. With both, 1,000 messages cost about
$0.50 on Claude Haiku 5.5 and $11 on Claude Sonnet 5.6 (measured on real traffic
in December 2026, at the prices then); a model on your own machine costs nothing.
The default of 5,000 requests a day is high enough that the tokens run out first.

Both limits cover all LLM filters and annotators together, per day in your
`Timezone`. The count is kept in the database (SQLite or MariaDB). **With
`Database.Enabled: false` it is in memory and starts again at every start.**
Before a call, the most it could use is counted, and replaced afterwards by what
the service reports, so calls in progress cannot pass a limit. A call the service
answers with an error counts as a request and no tokens. One that times out keeps
what was counted.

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

## Reasoning models and hosted services

Thinking is slow and costs tokens, so `reasoning_effort: none` is sent unless
`ReasoningEffort` says otherwise, and `<think>` blocks are removed before a reply
is read. Services differ in what they accept. These notes come from their
documentation and have not been tried against the services; a refused request is
logged with a hint.

| Service | `URL` | Settings |
| --- | --- | --- |
| Ollama | `http://127.0.0.1:11434/v1` | The defaults. A model that cannot stop thinking needs a larger `Timeout` |
| [OpenAI](https://developers.openai.com/api/docs/guides/reasoning) | `https://api.openai.com/v1` | Reasoning models: `Temperature: -1`, and `ReasoningEffort: low` if `none` is refused. Other models: `ReasoningEffort: omit` if it is refused |
| [Anthropic](https://platform.claude.com/docs/en/api/openai-sdk) | `https://api.anthropic.com/v1` | `Temperature: -1`. `ReasoningEffort` is ignored, so allow for thinking with a larger `MaxOutputTokens` and `Timeout` |
| [Gemini](https://ai.google.dev/gemini-api/docs/openai) | `https://generativelanguage.googleapis.com/v1beta/openai` | `none` switches thinking off on 2.5 models; later ones need `ReasoningEffort: low` |

All but Ollama on your own machine also need `APIKey` and
`MessageTextLeavesThisMachine: true`.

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
