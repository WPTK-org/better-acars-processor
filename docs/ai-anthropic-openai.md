# Signing in to Anthropic and OpenAI

[The LLM filter and annotator](llm.md) can sign in to these two services in
these ways. All send message text to the service, so each needs
`MessageTextLeavesThisMachine: true`.

| Way | `Auth` | For |
| --- | --- | --- |
| [API key](#api-keys) | unset or `apikey` | Anything |
| [Anthropic workload identity federation](#anthropic-workload-identity-federation) | `anthropicfederation` | Servers and CI with an identity provider |
| [The `ant` CLI's sign-in](#the-ant-clis-sign-in) | `antcli` | A computer you use yourself |
| [OpenAI workload identity federation](#openai-workload-identity-federation) | `openaifederation` | Servers and CI with an identity provider |

The last three get a short-lived access token, which is sent only to the
provider's own API over https. So set `Provider`, and leave `URL` out: a proxy,
a gateway, plain `http` or another service's address is reported as a problem in
the config, and no token is fetched for it. A copied `URL:
http://127.0.0.1:11434/v1` has to go too. `URL` may name `https://api.anthropic.com/v1`
for Anthropic, and for OpenAI `https://api.openai.com/v1` or a regional host of
its [data residency
guide](https://developers.openai.com/api/docs/guides/data-residency), such as
`https://eu.api.openai.com/v1`. Whether a federation token is accepted on a
regional host is for OpenAI to say: its guide speaks only of API keys.

A claude.ai Pro or Max subscription is not a way to sign in: its tokens are for
Anthropic's own applications. These notes come from the services'
documentation and have not been tried against the services.

## Anthropic's API

`Provider: anthropic` speaks Anthropic's [Messages
API](https://platform.claude.com/docs/en/api/messages), with the reply's schema
as [structured output](https://platform.claude.com/docs/en/build-with-claude/structured-outputs).

- No `temperature` is sent, whatever `Temperature` says: the API takes none.
- `ReasoningEffort`, such as `low`, is sent as the effort. Unset, `none` and
  `omit` send nothing.
- Newer models think before they answer, and thinking counts toward the reply's
  limit. If replies are cut off, raise `MaxOutputTokens` and `Timeout`.
- A refusal by the model is logged and the message goes on without an answer.

To use Anthropic's [OpenAI-compatible
API](https://platform.claude.com/docs/en/api/openai-sdk) instead, add
`API: chat`. A config that names `https://api.anthropic.com/v1` in `URL` and no
`Provider` already uses it, and keeps doing so.

## API keys

```yaml
      LLM:
        Provider: anthropic   # or openai
        Model: MODEL-NAME
        APIKey: file:secrets/model-key
        MessageTextLeavesThisMachine: true
        UserPrompt: Is a person writing about a problem on board?
```

See [keys and token files](llm.md#keys-and-token-files).

## Anthropic workload identity federation

Your identity provider (GitHub Actions, Kubernetes, AWS, Google Cloud, Entra ID,
Okta, SPIFFE or another OpenID Connect one) gives the program a short-lived
token, a JWT, and Anthropic exchanges it for an access token. No lasting key is
stored. See [Anthropic's
guide](https://platform.claude.com/docs/en/manage-claude/workload-identity-federation).

1. In the Claude Console, open [Workload
   identity](https://platform.claude.com/keys/workload-identity) and choose
   **Connect workload**. It registers your identity provider, a service account
   and a federation rule. The rule's scope needs to be no more than
   `workspace:inference`.
2. Note the rule's ID (`fdrl_...`), your organization's ID, the service
   account's ID (`svac_...`), and the workspace's ID (`wrkspc_...`) if the rule
   covers more than one.
3. Have your platform write the JWT to a file, and replace it there before it
   runs out.
4. Configure the step:

```yaml
      LLM:
        Provider: anthropic
        Model: MODEL-NAME
        Auth: anthropicfederation
        Anthropic:
          FederationRuleID: fdrl_...
          OrganizationID: 00000000-0000-0000-0000-000000000000
          ServiceAccountID: svac_...   # optional
          WorkspaceID: wrkspc_...      # if the rule covers more than one
          IdentityTokenFile: /var/run/secrets/anthropic.com/token
        MessageTextLeavesThisMachine: true
        UserPrompt: Is a person writing about a problem on board?
```

The file is read for every exchange, and the access token is kept until shortly
before it runs out. **Anthropic accepts a JWT that has a `jti` claim only once**,
unless that check is switched off for the issuer. So the file must have a new
one before the access token runs out, and a restart needs one that has not been
used. A refused exchange says only that it failed: the reason is in the
Console's [authentication
history](https://platform.claude.com/keys/workload-identity?tab=history).

If the service refuses an access token, the program exchanges the JWT again. It
does not when the JWT has a `jti`, or cannot be read, and the file still holds
the same one.

**Give each distinct block of settings its own identity token file.** Steps with
the same `Anthropic` settings and `MessageTextLeavesThisMachine` share one access
token. Steps that differ in any of these each exchange the JWT, so two that read
one file would send the same `jti` twice, and one of them would be refused.

## The `ant` CLI's sign-in

For a computer you use yourself. On a server, in a container or in CI, use
federation: Anthropic's documentation says the same.

1. Install [Anthropic's `ant`
   CLI](https://platform.claude.com/docs/en/cli-sdks-libraries/cli/quickstart)
   so that it is on the `PATH` of this program.
2. Run `ant auth login`, as the same user as the program. It signs in to the
   Claude Console, and the usage is billed to that organization.
3. Configure the step:

```yaml
      LLM:
        Provider: anthropic
        Model: MODEL-NAME
        Auth: antcli
        Anthropic:
          Profile: work   # optional: unset is ant's active profile
        MessageTextLeavesThisMachine: true
        UserPrompt: Is a person writing about a problem on board?
```

The program runs `ant auth print-credentials --access-token`, about once a
minute while messages are asked about, and `ant` renews the token itself. The
program reads none of `ant`'s files and never logs what `ant` writes. It runs
only a program called `ant` found on `PATH` by a full path, on Windows only an
`ant.exe`, never through a shell. Apache Ant is also called `ant`: put
Anthropic's first on `PATH`. A service run as another user has another sign-in,
or none.

## OpenAI workload identity federation

The same idea for OpenAI. See [OpenAI's
guide](https://developers.openai.com/api/docs/guides/workload-identity-federation).

1. In your OpenAI organization, add a workload identity provider for your
   identity provider, a service account, and a mapping from your workload's
   claims to it.
2. Note the provider's ID and the service account's ID.
3. Have your platform write the JWT to a file, and replace it there before it
   runs out.
4. Configure the step:

```yaml
      LLM:
        Provider: openai
        Model: MODEL-NAME
        Auth: openaifederation
        OpenAI:
          IdentityProviderID: ...
          ServiceAccountID: ...
          SubjectTokenFile: /var/run/secrets/openai.com/token
        MessageTextLeavesThisMachine: true
        UserPrompt: Is a person writing about a problem on board?
```

The JWT is sent only to `https://auth.openai.com/oauth/token`, and Anthropic's
only to `https://api.anthropic.com/v1/oauth/token`, whatever `URL` says. A
relative path of either file starts at the config file's folder.
