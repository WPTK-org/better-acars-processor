# OpenClaw

**Do not point this program at OpenClaw if you can point it at the model server
behind it.** OpenClaw runs an agent, and the program only needs a model:

- Radio messages are untrusted and anyone can transmit one. A message can be
  written to trick an agent that has tools, into running commands, reading files
  or sending things.
- OpenClaw's HTTP endpoint gives its caller operator-level control of the
  gateway. Its
  [documentation](https://docs.openclaw.ai/gateway/openai-http-api) says to treat
  it as full operator access: the gateway token in this program's config is an
  owner's credential.

The program logs this warning when it loads a config that asks OpenClaw.

## Point the program at the model server (recommended)

OpenClaw gets its models from a model server or a hosted service. Ask that one
directly, with `Provider` left unset for a server of your own.

### Find it in OpenClaw's config

1. `openclaw config file` prints where the config is, normally
   `~/.openclaw/openclaw.json`. `openclaw models status` shows the default model.
2. A model is written `provider/model`, such as `ollama/qwen3:8b`, in
   `agents.defaults.model.primary`, or in an agent's own entry under
   `agents.entries`. The part before the first `/` is the provider; the rest is
   the model.
3. Look for that provider under `models.providers`, and note its `baseUrl` and
   `api`. An agent's own `~/.openclaw/agents/<agent>/agent/models.json` wins over
   it. If the provider is not listed, OpenClaw is using its built-in address,
   the usual one in the table below.

### Set it here

| Server | Usual address in OpenClaw | `URL` here | `Model` here |
| --- | --- | --- | --- |
| Ollama | `http://127.0.0.1:11434` | `http://127.0.0.1:11434/v1` (**add `/v1`**) | the tag, such as `qwen3:8b` |
| LM Studio | `http://localhost:1234/v1` | `http://127.0.0.1:1234/v1` | as `/v1/models` lists it |
| llama.cpp `llama-server` | `http://127.0.0.1:8080/v1` | the same | as `/v1/models` lists it |
| vLLM | `http://127.0.0.1:8000/v1` | the same | as `/v1/models` lists it |

```bash
curl http://127.0.0.1:11434/v1/models   # the server's own names for its models
```

```yaml
      LLM:
        URL: http://127.0.0.1:11434/v1
        Model: qwen3:8b
        UserPrompt: Is a person writing about a problem on board?
```

If the server wants a key (`vllm serve --api-key`, for example), set `APIKey` or
`APIKeyFile` to it.

If OpenClaw uses a hosted service instead (`openai/...`, `anthropic/...` and so
on), set [`Provider`](llm.md#providers) to that service with an API key of your
own. A subscription that OpenClaw is signed in to cannot be used here.

### With Docker

In a container, `127.0.0.1` is the container itself.

| Where the model server runs | `URL` |
| --- | --- |
| In the same Compose project | `http://ollama:11434/v1`, using its service name |
| On the Docker host | `http://host.docker.internal:11434/v1` |

Docker Desktop (Windows and macOS) needs nothing more:
`host.docker.internal` reaches a server that listens on `127.0.0.1`.

On Linux only:

- `host.docker.internal` needs `extra_hosts:
  ["host.docker.internal:host-gateway"]` on this program's service.
- A server on the host must also listen on an address the container can reach.
  Use the Docker bridge address, usually `172.17.0.1` (for Ollama,
  `OLLAMA_HOST=172.17.0.1:11434`), and never `0.0.0.0`: Ollama has no login.
  This command prints the address:

  ```bash
  docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}'
  ```

  The server then no longer answers on `127.0.0.1`, so give its other clients,
  OpenClaw included, the bridge address too.

## If you must use OpenClaw

Give the program a gateway of its own, with an agent that can do nothing but
answer. This lowers the risk; it does not remove it. The token still controls
that gateway. These steps were tried with OpenClaw 2026.12.18 and a small Ollama
model.

1. Make a second gateway with its own config and state, and connect nothing to
   it: no channels, accounts, plugins or MCP servers.

   Run it as a separate OS user, or in a container of its own. `--profile` keeps
   config and state apart, but does not contain a stolen token: whoever has it
   can act as the user the gateway runs as.

   ```bash
   openclaw --profile acars onboard
   openclaw --profile acars config file
   ```

2. Put these settings in its config, with your own provider and model:

   ```json5
   {
     gateway: {
       mode: "local",
       bind: "loopback",
       port: 19789,
       auth: { mode: "token", token: "${OPENCLAW_GATEWAY_TOKEN}" }, // long and random
       http: { endpoints: { chatCompletions: { enabled: true } } }, // off by default
       controlUi: { enabled: false },
     },
     agents: {
       defaults: {
         model: { primary: "ollama/qwen3:8b" },
         skills: [],
         skipBootstrap: true, // no persona or "who am I" files
         contextInjection: "never",
       },
       entries: { acars: {} },
     },
     tools: {
       deny: ["*"],
       toolSearch: false, // or three tools for finding tools are still offered
       gatewayPolicy: { allow: [] }, // no tools, whatever else allows one
       elevated: { enabled: false },
     },
     browser: { enabled: false },
     cron: { enabled: false },
   }
   ```

   All of `deny`, `toolSearch` and the two bootstrap settings matter. In a test
   without `toolSearch: false`, the model was still offered `tool_search`,
   `tool_describe` and `dispatch_action`. With OpenClaw's starting files in the
   instructions, a small model chatted instead of answering, and every reply was
   refused.

3. Check it, and start it:

   ```bash
   openclaw --profile acars config validate
   openclaw --profile acars security audit
   openclaw --profile acars gateway
   ```

4. Point the program at it:

   ```yaml
         LLM:
           Provider: openclaw
           URL: http://127.0.0.1:19789/v1 # unset means port 18789
           Model: openclaw/acars # openclaw/ and the agent's name
           APIKey: ${OPENCLAW_GATEWAY_TOKEN}
           Timeout: 60
           UserPrompt: Is a person writing about a problem on board?
   ```

Never publish the gateway's port or put it on the internet. With both in Docker,
use `bind: "lan"` with a token, a private network and no published port, and the
gateway's service name in `URL`.

With the program in a container and the gateway on the host, do not set
`bind: "lan"`: that offers operator access to your network. Leave it on
loopback. Docker Desktop reaches it at
`http://host.docker.internal:19789/v1`. On Linux, give the program
`network_mode: host`, or put the gateway in Docker too.

After any change to OpenClaw, check that the agent still has no tools:
`tools.deny` and `tools.gatewayPolicy` do not limit people who manage the
gateway, or programs a model harness runs.

### What differs from a model server

- `Model` names an agent, not a model. The agent's own config picks the model.
- OpenClaw passes the reply's schema on only where the model's server takes it,
  so the program also puts it in the instructions. Every reply is checked, as
  from any model, and one that does not fit is refused.
- `reasoning_effort` is not sent: the endpoint does not take it.
  `ReasoningEffort` does nothing.
- OpenClaw adds instructions of its own to every question, so a call costs more
  tokens and time than asking the model does. Raise `Timeout`.
- Each question starts a new OpenClaw session, and OpenClaw keeps them, message
  text and the names in it included.
- The program sees a gateway on this machine, not where the agent's model is. If
  that is a hosted service, message text is sent there, whatever
  [`MessageTextLeavesThisMachine`](llm.md#where-the-message-text-goes) says.
