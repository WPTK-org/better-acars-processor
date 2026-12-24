# Signing in to a model service in a browser

The [LLM filter and annotator](llm.md) can sign in for you instead of taking a
key. Three services offer that to a program like this one. Nothing here has been
tried against the services themselves: it follows their documentation.

| `-llm-signin` | `Provider` | What you get | You need |
| --- | --- | --- | --- |
| `openrouter` | `openrouter` | An API key of your own, billed to your credits | An OpenRouter account |
| `chatgpt` | `openai` | Requests on your ChatGPT plan (a preview) | An eligible ChatGPT plan |
| `gemini` | `gemini` | A refresh token for your own Google OAuth client | Your own Google Cloud project, see [Gemini](#gemini) |

The set-up is the same for each:

1. Sign in once: `better-acars-processor -c config.yaml -llm-signin openrouter`.
   Open the address it prints and allow the program.
2. Set `Auth: signin` in the LLM block, and leave `URL` and `APIKey` out. A
   sign-in is only sent to the service's own `https` address: a config with any
   `URL` is refused.
3. Check it: `better-acars-processor -c config.yaml -llm-test` asks every
   configured model one made-up question and says which answer as asked. These
   are real requests, which may cost money or use up a plan's limit. They do not
   count against the daily limits.

`-llm-signout NAME` ends a sign-in. A running program sees it, or a new
sign-in, from its next request.

## Where the tokens are

In `signin.json`, in the config file's folder, with `signin.json.lock` beside it.
That folder must be writable, as tokens are renewed while the program runs. On
Linux and macOS the file is readable by its owner alone (mode 0600). On Windows
it gets an access list of the user who signed in, SYSTEM and Administrators, so
administrators can read it, and a service that runs as another user needs that
user to do the sign-in. A file that others can read is made private again when
it is read, and a symbolic link is refused. It is not encrypted. Keep it out of backups you share,
and out of version control.

Only one account for each service is kept. Stop copying the file around once it
works: ChatGPT's refresh token changes each time it is used, and a second copy
that uses an old one ends the sign-in. If a renewed token cannot be written, the
program logs a warning, keeps it in memory and goes on. It tries to write it
again while it runs and once when it stops, so make the folder writable again
before you stop it.

## From the web page

The web interface's server can also sign in, show which services are signed in
and sign out. It opens nothing on your machine: you open the address it gives.
OpenRouter shows a code. ChatGPT and Google send the browser to an address at
`127.0.0.1` where nothing listens, so the page does not load: copy the whole
address from the address bar and paste it back. A sign-in waits 15 minutes and
only the login that started it can finish it. The models a ChatGPT sign-in may
use are listed there too. For Gemini, save `SignIn:
{ClientID, ClientSecret}` in the config first.

## A headless machine or Docker

The browser is sent back to the program at an address of its own machine
(`127.0.0.1`). From a browser elsewhere that page does not load. Copy the whole
address from the address bar and paste it into the program, which waits for
either. OpenRouter's second address shows a code to paste instead.

With Docker, give the command a terminal, and the same volumes and variables the
program has. For the Compose example, in its folder:

```bash
docker compose run --rm better-acars-processor /better-acars-processor -llm-signin openrouter
docker compose run --rm better-acars-processor /better-acars-processor -llm-test
```

## OpenRouter

```yaml
      LLM:
        Provider: openrouter
        Auth: signin
        Model: MODEL-NAME
        MessageTextLeavesThisMachine: true
        UserPrompt: Is a person writing about a problem on board?
```

[OpenRouter's sign-in](https://openrouter.ai/docs/use-cases/oauth-pkce) makes an
API key in your account. The sign-in page lets you set a credit limit and an
expiry for it: set a limit. `-llm-signout openrouter` deletes the program's copy
only. Delete the key itself at <https://openrouter.ai/settings/keys>.

## ChatGPT

[Sign in with ChatGPT](https://developers.openai.com/siwc/token-sharing-open-source)
is a preview, for open-source programs you run yourself. Its
[terms](https://openai.com/policies/sign-in-with-chatgpt-terms/) limit it, and
you have to keep to them:

- Use it only on an installation that you control, on your own machine or on a
  remote one only you control, for your own requests.
- Do not use it for an instance that others use or that you host for others, and
  do not share the plan's use or `signin.json`.
- Using the plan while you are not there needs your consent. The program asks
  models as messages arrive, so the config is refused without
  `BackgroundUse: true`.

```yaml
      LLM:
        Provider: openai
        Auth: signin
        SignIn: {BackgroundUse: true}
        Model: MODEL-SLUG # -llm-signin chatgpt lists them
        Timeout: 60
        MessageTextLeavesThisMachine: true
        UserPrompt: Is a person writing about a problem on board?
```

What differs from an API key, because the service requires it:

- It uses the Responses API with `store: false` and `stream: true`.
- `Temperature` and `MaxOutputTokens` cannot be set, so the program cannot limit
  a reply's length. The daily token limit counts what the service reports.
- A request is never sent again. After the plan's usage limit is reached, the
  model is left alone for 15 minutes.
- Allow a longer `Timeout`: many of these models think before they answer.

See and limit what the program uses in ChatGPT under Settings, Usage.

Signing in again reuses the registration made the first time. To change to
another account, run `-llm-signout chatgpt` twice, which also forgets the
registration, and sign in. Instead of pasting an address on a remote machine you
may sign in on your own computer and copy `signin.json` over, as
[OpenAI describes](https://developers.openai.com/siwc/token-sharing-open-source/self-hosted-vms);
the copy then carries your computer's host ID, so pasting is better.

## Gemini

With a sign-in the program asks Gemini through its native `generateContent`
API, the one Google documents OAuth for, so `API` cannot be set. `Google:
{Project}` names the project the use is counted against (unset means
`GOOGLE_CLOUD_QUOTA_PROJECT`, else `GOOGLE_CLOUD_PROJECT`).

You sign in with your own OAuth client, as
[Google's guide](https://ai.google.dev/gemini-api/docs/oauth) says:

1. In a Google Cloud project, enable the Generative Language API and set up the
   consent screen.
2. Create an OAuth client of type **Desktop app**.
3. Put its ID and secret in the LLM block, then run `-llm-signin gemini`:

```yaml
      LLM:
        Provider: gemini
        SignIn:
          ClientID: ${GOOGLE_CLIENT_ID}
          ClientSecret: ${GOOGLE_CLIENT_SECRET} # or file:secrets/google-client
        Google: {Project: PROJECT-ID}
        Auth: signin
        Model: gemini-flash-latest
        MessageTextLeavesThisMachine: true
        UserPrompt: Is a person writing about a problem on board?
```

While the consent screen's publishing status is "Testing", Google ends the
sign-in after
[7 days](https://developers.google.com/identity/protocols/oauth2#expiration).
`-llm-signout gemini` revokes the token, which Google applies to every client of
the project, other installations included. A sign-in that fails after Google has
given tokens revokes nothing for that reason: to end them, disconnect the app at
<https://myaccount.google.com/connections>.

## Not offered

Claude.ai, xAI SuperGrok and Gemini CLI sign-ins are not open to other programs,
and another program's OAuth client ID is never used.
