# Google Cloud: Vertex AI and the Gemini API

Two providers reach Google's models. Both are part of the
[LLM filter and annotator](llm.md), so everything there applies, and both need
`MessageTextLeavesThisMachine: true`.

| `Provider` | Service | Signs in with |
| --- | --- | --- |
| `vertex` | Vertex AI, in your Google Cloud project | Google credentials (below) |
| `gemini` | The Gemini API | An API key, or Google credentials with `Auth: adc` |

The steps below come from Google's documentation and have not been run against
Google's services. Use [`Shadow: true`](llm.md#what-you-get) or a replay with
`-dry-run` for the first messages.

## Vertex AI

### 1. Set up the project

```bash
gcloud services enable aiplatform.googleapis.com --project PROJECT_ID
```

Whatever signs in needs the **Vertex AI User** role
(`roles/aiplatform.user`) on the project.

### 2. Configure the step

```yaml
      LLM:
        Provider: vertex
        Model: MODEL-NAME          # a Gemini model, or publisher/model
        MessageTextLeavesThisMachine: true
        UserPrompt: Is a person writing about a problem on board?
        Google:
          Project: PROJECT_ID
          Location: global         # or us, eu, or a region such as us-central1
```

- `Model` is `publisher/model`. A name that starts `gemini-` gets `google/`
  added. For [Claude models](#claude-models), it is the model's id.
- `Location` is `global` when unset. `us` and `eu` keep processing in the United
  States or the European Union. Not every model is in every location.
- `Project` can be left out if `GOOGLE_CLOUD_PROJECT` is set, the credentials
  name a project, or this runs on Google Cloud.
- No `URL` or `APIKey` is needed. `Auth` can be left unset: with no key, Vertex AI
  uses application default credentials.

Then choose how to sign in.

### Claude models

Claude on Vertex AI is asked with Anthropic's Messages API, at the model's
[`rawPredict` address](https://platform.claude.com/docs/en/build-with-claude/claude-on-vertex-ai),
with the same Google sign-ins.

```yaml
      LLM:
        Provider: vertex
        Model: claude-sonnet-5-6     # or anthropic/claude-sonnet-5-6
        MaxOutputTokens: 4000        # thinking counts against it
        Timeout: 30
        MessageTextLeavesThisMachine: true
        UserPrompt: Is a person writing about a problem on board?
        Google:
          Project: PROJECT_ID
          Location: global           # or us or eu
```

Before the first request:

1. Enable the model in
   [Model Garden](https://console.cloud.google.com/vertex-ai/model-garden).
2. Allow structured outputs. Every request uses them, and Google's
   [organization policy](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/partner-models/claude/structured-outputs)
   `constraints/vertexai.allowedPartnerModelFeatures` blocks them until it
   allows `structured_outputs`.
3. Some models want more, such as data sharing turned on for Claude Opus 5.6.
   The model's card says so.

Then:

- Use a model of version 4.5 or later: older ones have no structured outputs.
  Older ids carry their date after `@`, such as `claude-haiku-4-5@20251001`.
- Regional locations such as `us-east5` serve Claude Sonnet 4.6 and earlier
  only. Use `global`, `us` or `eu` for newer models.
- `Temperature` is not sent. `ReasoningEffort`, when set to more than `none`, is
  sent as the effort; not every model takes one.
- A `URL`, if you set one, stands for the part of the address before
  `/publishers`.

## Signing in

With `Google.CredentialsFile` unset, **application default credentials** are
looked for in this order:

1. the file `GOOGLE_APPLICATION_CREDENTIALS` names;
2. the file `gcloud auth application-default login` writes;
3. the service account of the Google Cloud machine this runs on.

A file is read again for every new token, so a rotated key needs no restart.
It must be a local file: a network share (`\\server\share`) or device path is
refused. Tokens last about an hour and are renewed shortly before they run out.

### On your own computer

```bash
gcloud auth application-default login
gcloud auth application-default set-quota-project PROJECT_ID
```

Nothing else is needed for Vertex AI. Your account needs Vertex AI User, and
**Service Usage Consumer** (`roles/serviceusage.serviceUsageConsumer`) on the
quota project. This is meant for trying things: your login expires and is
yours, not the program's.

### A service account key

For a server outside Google Cloud with no identity provider of its own. A key is
a password that does not expire, so prefer one of the other ways where you can.

```bash
gcloud iam service-accounts create acars-llm --project PROJECT_ID
gcloud projects add-iam-policy-binding PROJECT_ID \
  --member "serviceAccount:acars-llm@PROJECT_ID.iam.gserviceaccount.com" \
  --role roles/aiplatform.user
gcloud iam service-accounts keys create google-key.json \
  --iam-account acars-llm@PROJECT_ID.iam.gserviceaccount.com
```

```yaml
        Google:
          CredentialsFile: secrets/google-key.json  # relative to the config file
```

Keep the file readable only by the user the program runs as (user 10001 in the
container image).

### Workload identity federation

For a machine that already has an identity, from AWS, Azure or any OpenID Connect
provider, so that no key is stored. Create a workload identity pool and provider
([Google's guide](https://cloud.google.com/iam/docs/workload-identity-federation)),
let the pool's identity use the service account
(`roles/iam.workloadIdentityUser`), then write the credentials file:

```bash
gcloud iam workload-identity-pools create-cred-config \
  projects/PROJECT_NUMBER/locations/global/workloadIdentityPools/POOL/providers/PROVIDER \
  --service-account acars-llm@PROJECT_ID.iam.gserviceaccount.com \
  --credential-source-file /run/secrets/oidc-token \
  --output-file google-federation.json
```

Name it in `Google.CredentialsFile`. It holds no secret. The token may come from
a file, a URL or the AWS metadata service.

For your safety a file is **refused** if:

- it gets its token by running a program or uses a certificate source;
- one of its addresses (`token_uri`, `token_url`, `token_info_url`,
  `revoke_url`, `service_account_impersonation_url`) is not exactly the one
  Google's tools write, host and path;
- `credential_source.url` is plain `http` to another machine, or asks a
  link-local address for anything but Azure's
  `/metadata/identity/oauth2/token`;
- `credential_source.file` is on a network share or device path (it must also be
  an ordinary file of at most 64 KiB);
- it has a setting twice, or an AWS address that is not AWS's own.

With `BlockPrivateAddresses` on, a token URL on a private address must be in
`AllowedPrivateAddresses`.

### On Compute Engine, GKE or Cloud Run

With no credentials file (none set, none in `GOOGLE_APPLICATION_CREDENTIALS`,
none from `gcloud`), the program signs in **as the machine**: it takes a token
and, if `Project` is unset, the project from the metadata server, or from the
address in `GCE_METADATA_HOST`. Nothing else has to be set for that, so whoever
can edit the config can spend the machine's service account. Give it no more
roles than it needs.

Attach a service account with Vertex AI User to the machine, the Kubernetes
service account
([Workload Identity Federation for GKE](https://cloud.google.com/kubernetes-engine/docs/how-to/workload-identity))
or the Cloud Run service. Set nothing about credentials. A Compute Engine VM also
needs the `cloud-platform` access scope.

### Acting as another service account

```yaml
        Google:
          ImpersonateServiceAccount: acars-llm@PROJECT_ID.iam.gserviceaccount.com
```

Whatever signs in needs **Service Account Token Creator**
(`roles/iam.serviceAccountTokenCreator`) on that account, and the project needs
`iamcredentials.googleapis.com` enabled.

## The Gemini API with a key

Make a key in [Google AI Studio](https://aistudio.google.com/apikey).

```yaml
      LLM:
        Provider: gemini
        Model: MODEL-NAME
        APIKey: ${GEMINI_API_KEY}
        MessageTextLeavesThisMachine: true
        UserPrompt: Is a person writing about a problem on board?
```

## The Gemini API with Google credentials

`Auth: adc` uses the credentials above in place of a key, with the Gemini API's
own request format, which is the one Google documents OAuth for. Leave `API`
unset: setting it sends that API's format instead.

```bash
gcloud services enable generativelanguage.googleapis.com --project PROJECT_ID
```

For your own login, Google needs a Desktop app OAuth client of your project
([its guide](https://ai.google.dev/gemini-api/docs/oauth)):

```bash
gcloud auth application-default login --client-id-file=client_secret.json \
  --scopes='https://www.googleapis.com/auth/cloud-platform,https://www.googleapis.com/auth/generative-language.retriever'
```

```yaml
      LLM:
        Provider: gemini
        Auth: adc
        Model: MODEL-NAME
        MessageTextLeavesThisMachine: true
        UserPrompt: Is a person writing about a problem on board?
        Google:
          Project: PROJECT_ID   # the project the use is counted against
```

The identity needs Service Usage Consumer on that project.

## Gemini models and your settings

- `ReasoningEffort` unset or `none` switches thinking off on 2.5 models other
  than Pro. Later models cannot stop thinking, so they get the least they have
  (`minimal` or `low`). Thinking counts against `MaxOutputTokens`: raise it, and
  `Timeout`, if replies are cut off.
- From Gemini 3.6 on, `Temperature` is not sent, as Google ignores it.
- For a name with no version, such as `gemini-flash-latest`, neither is sent
  unless you set `ReasoningEffort`.

## Where a token may go

A Google access token can open much more than one model, so it is sent only to
`https://...googleapis.com` or to this machine, whatever `URL` says.

## When it does not work

| Message | Do this |
| --- | --- |
| no Google credentials found | Set up one of the ways under [Signing in](#signing-in) |
| no Google Cloud project | Set `Google.Project` |
| 403 from `aiplatform` | Grant Vertex AI User; enable `aiplatform.googleapis.com` |
| 403 from `generativelanguage` | Grant Service Usage Consumer; enable the API |
| 404 | Check the model's name and that it is in your `Location` |
| 429 | Your quota is used up; the wait Google asks for is kept to |
