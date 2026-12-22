# Webhook recipes

The `Webhook` receiver can post to many services without a receiver of their
own. Each block below is a complete `Steps` list: copy the `Webhook` part into
your config and put your filters before it. `${NAME}` is read from the
environment. Keep secrets there, or in a file (`Value: file:PATH`), and not in
the config.

A test loads every block on this page and sends a made-up message with it to a
fake server. It does not talk to the real services, so check each service's own
documentation for its limits.

If a source has `SelectedFields`, it must list every field the recipe reads, or
the field is empty and Loki, for one, refuses the message. The list in
[config_example.yaml](../examples/config_example.yaml) has them all.

`json` writes a value with its quotes and escaping, so use it, without quotes of
your own, for anything that goes into JSON.

## ntfy

[Publishing to ntfy](https://docs.ntfy.sh/publish/). The body is the message;
the title, priority and tags are headers. A topic on ntfy.sh is readable by
anyone who knows its name, so treat it as public.

```yaml
Steps:
  - Send:
      Webhook:
        URL: https://ntfy.sh/${NTFY_TOPIC}
        Method: POST
        Headers:
          - { Name: Content-Type, Value: text/plain; charset=utf-8 }
          - { Name: Title, Value: ACARS message }
          - { Name: Priority, Value: default }
          - { Name: Tags, Value: airplane }
        PayloadGoTemplate: |-
          {{ index . "ACARSProcessor.TailCode" | default "unknown aircraft" }}: {{ index . "ACARSProcessor.MessageText" | default "(no text)" | trunc 1000 }}
```

## Pushover

[Pushover message API](https://pushover.net/api), which takes at most 1024
characters.

```yaml
Steps:
  - Send:
      Webhook:
        URL: https://api.pushover.net/1/messages.json
        Method: POST
        PayloadGoTemplate: |-
          {
            "token": "${PUSHOVER_TOKEN}",
            "user": "${PUSHOVER_USER}",
            "title": {{ json (index . "ACARSProcessor.TailCode" | default "ACARS message") }},
            "message": {{ json (index . "ACARSProcessor.MessageText" | default "(no text)" | trunc 1024) }}
          }
```

## Loki

[Loki push API](https://grafana.com/docs/loki/latest/reference/loki-http-api/),
one entry a request. The timestamp is in nanoseconds, as a string. Do not make
a label of anything with many values, such as the tail code.

```yaml
Steps:
  - Send:
      Webhook:
        URL: http://loki:3100/loki/api/v1/push
        Method: POST
        PayloadGoTemplate: |-
          {
            "streams": [
              {
                "stream": { "job": "acars" },
                "values": [
                  [
                    "{{ index . "ACARSProcessor.UnixTimestampMs" }}000000",
                    {{ json (printf "%s %s" (index . "ACARSProcessor.TailCode" | default "-") (index . "ACARSProcessor.MessageText" | default "(no text)")) }}
                  ]
                ]
              }
            ]
          }
```

## InfluxDB

[InfluxDB v2 write API](https://docs.influxdata.com/influxdb/v2/api/#operation/PostWrite)
with line protocol. `printf "%q"` quotes a text field; `json` is not for line
protocol. A line break in a message is stored as `\n`.

```yaml
Steps:
  - Send:
      Webhook:
        URL: http://influxdb:8086/api/v2/write?org=${INFLUX_ORG}&bucket=${INFLUX_BUCKET}&precision=ms
        Method: POST
        Headers:
          - { Name: Authorization, Value: "Token ${INFLUX_TOKEN}" }
          - { Name: Content-Type, Value: text/plain; charset=utf-8 }
        PayloadGoTemplate: |-
          acars tail={{ printf "%q" (index . "ACARSProcessor.TailCode" | default "") }},label={{ printf "%q" (index . "ACARSProcessor.Label" | default "") }},text={{ printf "%q" (index . "ACARSProcessor.MessageText" | default "") }}{{ with index . "ACARSProcessor.UnixTimestampMs" }} {{ . }}{{ end }}
```

## OpenSearch

[Index one document](https://docs.opensearch.org/latest/api-reference/document-apis/index-document/).
`OPENSEARCH_AUTH` is `user:password` in base64. The server's TLS certificate
must be one your system trusts.

```yaml
Steps:
  - Send:
      Webhook:
        URL: https://opensearch:9200/acars/_doc
        Method: POST
        Headers:
          - { Name: Authorization, Value: "Basic ${OPENSEARCH_AUTH}" }
        PayloadGoTemplate: |-
          {
            {{ with index . "ACARSProcessor.ReceivedAtISO8601" }}"@timestamp": {{ json . }},{{ end }}
            "tail": {{ json (index . "ACARSProcessor.TailCode") }},
            "flight": {{ json (index . "ACARSProcessor.FlightNumber") }},
            "label": {{ json (index . "ACARSProcessor.Label") }},
            "text": {{ json (index . "ACARSProcessor.MessageText") }}
          }
```
