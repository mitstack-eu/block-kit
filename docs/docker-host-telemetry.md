# Sending a Docker host's logs and metrics

This page is for the author of a block that builds a Docker host and wants its
system log, its containers' logs and its metrics in the organisation's own
monitoring. `dockerhost.Telemetry` renders two files that run the OpenTelemetry
Collector, an open-source program that reads logs and metrics and sends them on.
Your block supplies the rest: a script on the host that fetches the token.

## Rendering the two files

Require the monitoring by type, as `requires: [{type: scaleway.cockpit}]`. The
platform hands your block its addresses.

```go
t := dockerhost.Telemetry{Containers: []string{"pull-agent"}}
config, err := t.Config(dockerhost.OTLPBackend(d.Bindings["scaleway.cockpit"]), d.SubscriptionID)
if err != nil {
	return err
}
unit, err := t.Unit()
```

`Containers` names the containers to read beside the edge, the web server in front
of the apps, which is always read. The configuration belongs at `config.yaml` in
`dockerhost.TelemetryDir`. The unit, `dockerhost.TelemetryUnitName`, runs the image
`dockerhost.TelemetryImage`, which is pinned by digest.

`Config` refuses an address that is not `https` or is missing, a missing or invalid
header name, and an empty subscription. Both calls refuse an unsafe container name,
one given twice, and the edge's own.

The Collector masks values shaped like a password, token, key, email address, IP
address or card number before they leave the host. It stamps your subscription id
on every record of the host itself, over any the record claims. A record that an app
sends carries [the app's own](#records-from-programs-and-apps).

The unit looks up each container's log file when it starts. It fails while one is
missing, and systemd tries again every 15 seconds. Restart it after you recreate a
container. The Collector reads each log from its end, so lines written while it was
stopped are never sent.

## Fetching the push token

Run a script on a timer, for example every five minutes. It asks the platform for a
[lease](run-an-operator.md#asking-for-a-lease-from-your-server) with the host's own
report token:

```json
{"resource": "scaleway.cockpit", "want": {"signals": "metrics,logs"}}
```

The answer holds a token that can send and cannot read, the addresses and the
header, and expires within a day:

```json
{"credential": {"token": "…", "otlpMetricsEndpoint": "https://…", "otlpLogsEndpoint": "https://…",
  "otlpTokenHeader": "X-TOKEN"}, "expiresAt": "2026-12-02T20:00:00Z"}
```

The script writes the token to the file `token` in
`TelemetryDir`, readable by root alone, and leases a new one when 11 hours or less
are left.

`TelemetryDir` is in memory, so a reboot empties it. Keep the source of the
configuration on disk, where only your block can write. After a reboot the script
writes the token and `config.yaml` again and restarts the unit. Until then nothing is sent.

To see whether the monitoring refuses data, read
`otelcol_exporter_send_failed_metric_points` and
`otelcol_exporter_send_failed_log_records` at `dockerhost.TelemetryMetrics`,
`http://127.0.0.1:8888/metrics`.

## Trusting the configuration

The Collector runs as root and can read the whole disk, so the host must take its
configuration only from your block. If the file travels through a repository that
apps can also write to, check it:

1. Render the configuration once per release with placeholders, such as
   `https://otlp-backend.invalid/v1/logs`. `Config` accepts any `https` address,
   header name and subscription text.
2. Let your operator answer the sha256 of each host file, over its exact bytes with
   the last line break included. The kit has no helper for this.
3. On the host, fetch those sums through the platform's `https` address, never from
   the repository, and take a file only when its sum matches.
4. Put the lease's addresses and header, and the host's subscription, in place of
   the placeholders.

## Records from programs and apps

A program on the host posts its log records to `dockerhost.TelemetryOTLPLogs`,
`http://127.0.0.1:4318/v1/logs`, with `Content-Type: application/json`. The body is
OTLP, the format the Collector takes:

```json
{"resourceLogs": [{"scopeLogs": [{"logRecords": [{"body": {"stringValue": "backup done"}}]}]}]}
```

An app cannot reach that address. It posts to `/v1/logs`, `/v1/metrics` or
`/v1/traces` on port `dockerhost.TelemetryAppPort`, 4319, at the gateway of Docker's
`bridge` network. This prints the gateway, often `172.17.0.1`:

```bash
docker network inspect -f "{{(index .IPAM.Config 0).Gateway}}" bridge
```

Each app sends its user and password with HTTP basic auth, and each needs a login of
its own, so that no app can send records in another's name. Your agent on the host makes them:

- The user is `<app>.<subscription>`, such as `shop.sub_0000000shop1`, with a random
  password.
- Write one line for each app in `dockerhost.TelemetryAppLogins`, in the form
  `htpasswd -nbs <user> <password>` prints. Give the file mode `0600`, because its
  reader can try to guess the passwords.
- Restart the unit after each change, and write the file again after a reboot.

The Collector puts the login's app and subscription on each record, as
`service.namespace` and `mitstack.subscription.id`, over whatever the record claims. It sends traces only when the monitoring block gives an
`otlpTracesEndpoint`.

## Testing the unit

This runs the unit against the real Collector image and a fake monitoring service:

```bash
go test -tags telemetrycollector -run '^TestTelemetryCollector_' ./helpers/dockerhost
```
