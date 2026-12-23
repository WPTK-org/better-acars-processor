# Amazon Bedrock

The [LLM filter and annotator](llm.md) can ask a model on Amazon Bedrock, signed
with a Bedrock API key or with AWS credentials. These notes come from AWS's
documentation and have not been tried against the service.

Bedrock runs in AWS, so `MessageTextLeavesThisMachine: true` is needed.

```yaml
      LLM:
        Provider: bedrock
        Model: us.anthropic.claude-haiku-4-5-20251001-v1:0
        AWS:
          Region: us-east-1
        MessageTextLeavesThisMachine: true
        UserPrompt: Is a person writing about a problem on board?
```

No `URL` is needed: it is made from the Region. The Region is `AWS.Region`, or
the one in a `Model` that is an ARN, or `AWS_REGION`, `AWS_DEFAULT_REGION` or the
profile's. Set `URL` only for a VPC endpoint or the `bedrock-mantle` endpoint.

The AWS European Sovereign Cloud (`eusc-`) and the isolated Regions (`-iso`)
have addresses of their own, which this program does not know. There, set `URL`
and an API key.

AWS credentials, and the key in `AWS_BEARER_TOKEN_BEDROCK`, are only sent over
https to Bedrock's own addresses (`bedrock-runtime` and `bedrock-mantle`, VPC
endpoints included). Another `URL`, such as a proxy of your own, needs `APIKey`
or `APIKeyFile`.

## Signing in

With `Auth` unset, the first of these is used:

1. `APIKey` or `APIKeyFile`, a Bedrock API key.
2. `AWS.AccessKeyID`, `AWS.Profile` or `AWS.RoleARN`: AWS credentials.
3. `AWS_BEARER_TOKEN_BEDROCK` in the environment, a Bedrock API key.
4. AWS credentials from the SDK's default chain.

`Auth: sigv4` always signs with AWS credentials, and `Auth: apikey` requires a
key.

### API key

Make a key in the Bedrock console under API keys, and set it here or in
`AWS_BEARER_TOKEN_BEDROCK`:

```yaml
        Provider: bedrock
        APIKey: ${BEDROCK_API_KEY}
        AWS:
          Region: us-east-1
```

A short-term key lasts 12 hours at most, so put it in a file that another
program renews, and name it in `APIKeyFile`. AWS recommends long-term keys for
trying Bedrock out only. The key's identity needs `bedrock:CallWithBearerToken`
as well as the permissions below.

### IAM user or role

Give the access key here, or leave `AWS` to the default chain
(`AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`, or the credentials file):

```yaml
        AWS:
          Region: us-east-1
          AccessKeyID: ${AWS_ACCESS_KEY_ID}
          SecretAccessKey: file:secrets/aws-secret
          # SessionToken: with temporary keys
```

To assume a role with that identity, or with whichever the chain finds:

```yaml
        AWS:
          Region: us-east-1
          RoleARN: arn:aws:iam::111122223333:role/acars-bedrock
          # ExternalID: if the role's trust policy asks for one
```

### Profiles and SSO

`AWS.Profile` names a profile of `~/.aws/config` or `~/.aws/credentials`
(`AWS_CONFIG_FILE` and `AWS_SHARED_CREDENTIALS_FILE` move them). Its SSO,
assumed role, web identity and `credential_process` settings all work. An SSO
sign-in has to be made and renewed with `aws sso login --profile NAME`, so it
suits a machine you sit at, not one that runs unattended. A service runs as its
own user, whose home folder has to hold the files.

The files are read again after Bedrock refuses the credentials (at most once a
minute) or when none can be had, so keys that another program replaces are
picked up.

A chosen profile (`AWS.Profile`, `AWS_PROFILE` or `AWS_DEFAULT_PROFILE`) that
gives no credentials, or is not there, does not fall back to the EC2 instance's
role. To use that role through a profile, put
`credential_source = Ec2InstanceMetadata` in it, with the `role_arn` to assume.

### EC2, ECS and EKS

Set the Region only. The instance profile, ECS task role, EKS Pod Identity or
web identity (IRSA) is found and renewed on its own. The instance metadata and
container credential addresses are reached directly, whatever
`BlockPrivateAddresses` and the proxy settings say. In a container on EC2, the
instance's metadata hop limit has to be 2.

On a machine that is not in AWS, set `AWS_EC2_METADATA_DISABLED=true`. Without
it, when no other credentials are found, the instance metadata address is asked,
which on another cloud or network may be answered by something else.

`AWS_CA_BUNDLE` is not supported.

## IAM policy

`bedrock:InvokeModel` covers both APIs used here. An inference profile needs the
permission on the profile and on the foundation model in each Region it routes
to. Narrow the model names to the ones you use.

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": "bedrock:InvokeModel",
      "Resource": [
        "arn:aws:bedrock:*::foundation-model/*",
        "arn:aws:bedrock:*:111122223333:inference-profile/*",
        "arn:aws:bedrock:*:111122223333:application-inference-profile/*",
        "arn:aws:bedrock:*:111122223333:project/default"
      ]
    },
    {
      "Effect": "Allow",
      "Action": "bedrock:CallWithBearerToken",
      "Resource": "*"
    }
  ]
}
```

The second statement is only for API keys. Some third-party models also need a
one-time AWS Marketplace subscription, made by an administrator.

The `bedrock-mantle` endpoint has IAM actions of its own, and requests to it are
signed for the service `bedrock-mantle`:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": "bedrock-mantle:CreateInference",
      "Resource": "arn:aws:bedrock-mantle:*:111122223333:project/*"
    },
    {
      "Effect": "Allow",
      "Action": "bedrock-mantle:CallWithBearerToken",
      "Resource": "*"
    }
  ]
}
```

## Models

`Model` is what AWS calls the model ID on the model's card:

| Form | Example |
| --- | --- |
| Model in your Region | `openai.gpt-oss-20b-1:0` |
| Cross-Region inference profile | `us.anthropic.claude-haiku-4-5-20251001-v1:0`, `eu.amazon.nova-pro-v1:0`, `global.anthropic.claude-sonnet-4-6` |
| ARN of a profile or a provisioned or custom model | `arn:aws:bedrock:us-east-1:111122223333:application-inference-profile/abc123` |

Many newer models can only be asked through an inference profile.

### Which API

Bedrock has two APIs this program uses, and the one is chosen from the model's
ID:

- OpenAI chat completions (`/openai/v1`): `openai.`, `xai.`, `qwen.`, `zai.`,
  `nvidia.`, `minimax.`, `deepseek.v3`, Gemma, Kimi K2.5 and K3, and newer
  Mistral models.
- Converse: Claude, Nova, Llama, Cohere, AI21, older Mistral models and anything
  not listed, ARNs that do not name the model included.

`API: chat` or `API: converse` chooses for you. Grok 4.3 and Gemma 4 are served
on the `bedrock-mantle` endpoint only: set `URL` to
`https://bedrock-mantle.REGION.api.aws/openai/v1`.

Claude 4.5 and later, and the models of the first list, are held to the reply's
format by Bedrock. The others are given it in the instructions, and may fail
more often. Every reply is checked, and a wrong one is dropped.

### ReasoningEffort and Temperature

Unset, each model gets what it takes:

| Model | `ReasoningEffort` | `Temperature` |
| --- | --- | --- |
| Claude before 5 | none sent | none sent |
| Claude Sonnet 5, Opus 5, Haiku 5.5 | thinking off | none sent |
| Claude Sonnet 5.5 | no up-front thinking | none sent |
| Claude Sonnet 5.6, Opus 5.5 and later, Fable | `low` (it cannot stop thinking) | none sent |
| `openai.gpt-oss` | `low` (it cannot stop thinking) | 0 |
| OpenAI GPT-5 and later | `none` (chat) | none sent |
| `xai.` | none sent | none sent |
| Others | none sent | 0 |

A `ReasoningEffort` of `low` or more that you set is sent to Claude, Nova 2 and
every chat completions model, but to no other Converse model.

Thinking counts against `MaxOutputTokens` (512 for a filter, 1536 for an
annotator). If replies are cut off, raise it, and `Timeout` with it. Bedrock can
also take over a minute on the first use of a new reply format.

## When it fails

- Throttling (429, 503) is retried within `Timeout`, after `Retry-After` when
  Bedrock sends it.
- 403 means the key or credentials were refused, the permission or model access
  is missing, or the clock is wrong. A clock that is off is corrected from
  Bedrock's reply and the request signed again.
- 404 or 400 usually means the model is not offered in that Region under that
  ID. Try the inference profile ID.
- A reply stopped by a guardrail or content filter is treated as a refusal.

## Sources

- [Model cards](https://docs.aws.amazon.com/bedrock/latest/userguide/model-cards.html)
- [Converse](https://docs.aws.amazon.com/bedrock/latest/APIReference/API_runtime_Converse.html)
  and [chat completions](https://docs.aws.amazon.com/bedrock/latest/userguide/inference-chat-completions.html)
- [Structured outputs](https://docs.aws.amazon.com/bedrock/latest/userguide/structured-output.html)
- [API keys](https://docs.aws.amazon.com/bedrock/latest/userguide/api-keys-use.html)
- [`bedrock-mantle` signing service](https://docs.aws.amazon.com/bedrock/latest/userguide/bedrock-managed-agents-openai-migrate.html)
  and [IAM actions](https://docs.aws.amazon.com/service-authorization/latest/reference/list_amazonbedrockpoweredbyawsmantle.html)
- [Credential providers](https://docs.aws.amazon.com/sdkref/latest/guide/standardized-credentials.html)
