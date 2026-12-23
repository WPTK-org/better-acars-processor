# Azure OpenAI and Microsoft Foundry

Steps to use a model deployed in Azure with the [LLM filter and
annotator](llm.md). The program calls the
[v1 API](https://learn.microsoft.com/en-us/azure/foundry/openai/api-version-lifecycle),
`.../openai/v1/chat/completions`, which needs no `api-version`. These steps
follow Microsoft's documentation and have not been tried against Azure.

Message text leaves your machine, so every setup needs
`MessageTextLeavesThisMachine: true`. It can name people.

[Claude models in Foundry](#claude-models) are asked with Anthropic's Messages
API instead.

## Before you start

1. Create an Azure OpenAI or Foundry resource, with a custom subdomain name.
2. Deploy a model. It must take structured replies. Note the **deployment
   name**: that is `Model`.
3. Note the resource's name or endpoint.

## The address

Set one of these, not both:

- `Azure.ResourceName: my-resource` gives
  `https://my-resource.openai.azure.com/openai/v1`.
- `URL`: the resource's endpoint (`https://my-resource.openai.azure.com` or
  `https://my-resource.services.ai.azure.com`), a Foundry project's endpoint
  (`.../api/projects/NAME`), the base ending in `/openai/v1`, or a deployment's
  target URI. `/openai/v1` is added or put in place as needed. Another path,
  such as an API Management gateway's, is used as it is. A gateway takes an API
  key, not Entra ID.

## API key

```yaml
      LLM:
        Provider: azure
        Model: my-deployment
        Azure:
          ResourceName: my-resource
        APIKey: ${AZURE_OPENAI_API_KEY} # or file:secrets/azure-key, or APIKeyFile
        MessageTextLeavesThisMachine: true
        UserPrompt: Is a person writing about a problem on board?
```

The key is sent in the `api-key` header. It gives full access to the resource,
and no role limits it. Microsoft recommends Entra ID instead, and a resource can
have key access switched off.

## Microsoft Entra ID

With Entra ID, `Auth` names how to sign in, no key is set, and the identity
needs a role on the resource:

| Resource | Role |
| --- | --- |
| Azure OpenAI | Cognitive Services OpenAI User |
| Microsoft Foundry | [Foundry User](https://learn.microsoft.com/en-us/azure/foundry/concepts/rbac-foundry) (formerly Azure AI User) |

Assign it in the Azure portal under the resource's **Access control (IAM)**, or:

```bash
az role assignment create --assignee APP_OR_IDENTITY_CLIENT_ID \
  --role "Cognitive Services OpenAI User" \
  --scope /subscriptions/SUB/resourceGroups/GROUP/providers/Microsoft.CognitiveServices/accounts/my-resource
```

A new assignment can take some minutes to work.

An Entra ID token is sent only over `https://` to Azure's own domains
(`openai.azure.com`, `services.ai.azure.com`, `cognitiveservices.azure.com`,
their government and China forms and the like), whatever `URL` says. A gateway
takes an API key. That includes API Management on `azure-api.net`, where anyone
with an Azure subscription can register a name.

`CertificateFile`, `FederatedTokenFile` and `APIKeyFile` must be on this
machine: a network share (`\\server\share`) or device path (`\\?\`, `\\.\`) is
refused. This also applies to a relative path when the config file is on a
share.

### Service principal with a client secret

1. In Microsoft Entra ID, **App registrations**, **New registration**. Note the
   Application (client) ID and Directory (tenant) ID.
2. **Certificates & secrets**, **New client secret**. Copy the secret's
   **Value**, not its ID. It expires, so note when.
3. Give the application the role.

```yaml
        Auth: azure-secret
        Azure:
          ResourceName: my-resource
          TenantID: ${AZURE_TENANT_ID}
          ClientID: ${AZURE_CLIENT_ID}
          ClientSecret: file:secrets/azure-client-secret
```

### Service principal with a certificate

1. Register the application as above.
2. Make a certificate, and upload its public part under **Certificates &
   secrets**, **Certificates**.

   ```bash
   openssl req -x509 -newkey rsa:2048 -nodes -days 365 -subj /CN=acars \
     -keyout key.pem -out public.pem
   cat public.pem key.pem > secrets/azure.pem
   ```

3. Give the application the role.

```yaml
        Auth: azure-certificate
        Azure:
          ResourceName: my-resource
          TenantID: ${AZURE_TENANT_ID}
          ClientID: ${AZURE_CLIENT_ID}
          CertificateFile: secrets/azure.pem
          # CertificatePassword: file:secrets/pfx-password # PFX files only
```

The file is PEM, with the certificate and its unencrypted key, or PFX
(`.pfx`, `.p12`). Keep it readable by the program alone. It is read again for
each new token, so it can be replaced while the program runs. A PFX file that
asks for so many password rounds that it does not open in time is refused.

### Managed identity

For a program that runs in Azure (a virtual machine, App Service, Container
Apps, Arc and others). No secret is kept.

1. Switch on the system-assigned identity of the machine or app, or create a
   user-assigned one and add it there.
2. Give the identity the role.

```yaml
        Auth: azure-managed-identity
        Azure:
          ResourceName: my-resource
          # For a user-assigned identity, one of:
          # ClientID: 00000000-0000-0000-0000-000000000000
          # ManagedIdentityResourceID: /subscriptions/SUB/resourceGroups/GROUP/providers/Microsoft.ManagedIdentity/userAssignedIdentities/NAME
```

In Docker on an Azure virtual machine, the container must be able to reach
`169.254.169.254`.

### Workload identity (Kubernetes)

For AKS, or any cluster that Entra ID trusts.

1. Enable the OIDC issuer and workload identity on the cluster.
2. Create a user-assigned identity or app registration, and add a
   [federated credential](https://learn.microsoft.com/en-us/azure/aks/workload-identity-deploy-cluster)
   for the pod's service account.
3. Label the pod `azure.workload.identity/use: "true"`, annotate the service
   account with the client ID, and give the identity the role.

```yaml
        Auth: azure-workload-identity
        Azure:
          ResourceName: my-resource
```

AKS sets `AZURE_TENANT_ID`, `AZURE_CLIENT_ID` and `AZURE_FEDERATED_TOKEN_FILE`.
Elsewhere, set `TenantID`, `ClientID` and `FederatedTokenFile`. The file is read
again as its token changes, at most ten minutes late.

### The default chain

`Auth: azure-default` tries what Azure's libraries try, in order: the `AZURE_`
variables, workload identity, managed identity, then the sign-in of developer
tools such as `az login` (which runs `az` as a program). It is convenient on
your own machine. For a server, name the one way you mean: errors are clearer,
and nothing else is picked up by accident. `TenantID` narrows it to a tenant.
Once one way has worked, the program stays with it until it restarts, so a
certificate named by `AZURE_CLIENT_CERTIFICATE_PATH` is read once: restart after
replacing it, or use `Auth: azure-certificate`, which reads the file again.

## Government and China clouds

```yaml
        Azure:
          ResourceName: my-resource
          Cloud: usgovernment # or china
```

| `Cloud` | Address from `ResourceName` | Sign-in | `Scope` when unset |
| --- | --- | --- | --- |
| `public` (default) | `.openai.azure.com` | `login.microsoftonline.com` | `https://ai.azure.com/.default` |
| `usgovernment` | `.openai.azure.us` | `login.microsoftonline.us` | `https://cognitiveservices.azure.us/.default` |
| `china` | `.openai.azure.cn` | `login.chinacloudapi.cn` | `https://cognitiveservices.azure.cn/.default` |

With `Cloud` unset, `azure-secret` and `azure-certificate` always sign in to the
public cloud. `azure-workload-identity` and `azure-default` also heed
`AZURE_AUTHORITY_HOST`, which AKS sets.

`Azure.Scope` takes `https://ai.azure.com/.default` or
`https://cognitiveservices.azure.com/.default` (or its `.us` or `.cn` form), and
nothing else.

If your resource's endpoint differs, set `URL`. If Azure refuses the token
(401), some resources want `Azure.Scope:
https://cognitiveservices.azure.com/.default` (or its government or China form).

## Claude models

A Claude model deployed in Foundry is asked at
`https://my-resource.services.ai.azure.com/anthropic/v1/messages`, with
[Anthropic's Messages API](https://platform.claude.com/docs/en/build-with-claude/claude-in-microsoft-foundry),
and signs in as above: an API key, or any of the Entra ID ways.

```yaml
      LLM:
        Provider: azure
        Model: claude-sonnet-5-6       # the deployment's name
        Azure:
          ResourceName: my-resource
        APIKey: ${AZURE_FOUNDRY_API_KEY}
        MaxOutputTokens: 4000          # thinking counts against it
        Timeout: 30
        MessageTextLeavesThisMachine: true
        UserPrompt: Is a person writing about a problem on board?
```

- A deployment whose name starts `claude-` is taken to be Claude. For another
  name, set `API: messages`.
- `URL`, in place of `ResourceName`, may be the resource's endpoint, the base
  ending in `/anthropic`, or the deployment's target URI.
- `Temperature` is not sent. `ReasoningEffort`, when set to more than `none`, is
  sent as the effort; not every model takes one.
- With Entra ID, the role is **Foundry User** or **Cognitive Services User**,
  and the scope is the default, `https://ai.azure.com/.default`.
- Microsoft documents Claude in the public cloud only, so `ResourceName` with a
  government or China `Cloud` is refused.

## Reasoning models

Reasoning models (the o series, GPT-5 and later) take no `temperature`, and
some cannot switch thinking off:

```yaml
        Temperature: -1        # send none
        ReasoningEffort: low   # if none is refused
        Timeout: 30
        MaxOutputTokens: 4000  # thinking counts against it
```

## When it does not work

| Log says | Check |
| --- | --- |
| `unable to sign in: Entra ID gave no token` and an `AADSTS` code | The hint beside it |
| 401 | The key, or the tenant and `Scope`; key access may be off |
| 403 | The role, and the resource's firewall or private endpoint |
| 404 | `Model` is the deployment name; the address ends in `/openai/v1` |
| 429 | The deployment's quota. The wait Azure asks for (`retry-after-ms`) is kept |
| `content filter blocked the message` | Azure's [content filter](https://learn.microsoft.com/en-us/azure/foundry/openai/concepts/content-filter) refused this message's text. It goes on without AI and does not count against the service |

No error or log line repeats a token, a secret or what Azure replied.

Token requests carry no message text. They go to Microsoft's sign-in address or
to the managed identity endpoint the platform gives. The latter is a local
address. `azure-managed-identity` and `azure-default` reach it directly, without
a proxy, and also with `BlockPrivateAddresses` on. The other sign-ins get no
such exception.

`ACARSProcessorSettings.LLM.DailyRequestLimit` and `DailyTokenLimit` apply to
Azure as to any model: see [Daily limits](llm.md#daily-limits).
