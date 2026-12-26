# Serving logs

This page is for a block author who wants a user to see their app's recent log
lines. The console shows them under Troubleshoot, and an AI tool reads them with
`get_app_logs`. It says how your block returns the lines, how a person narrows
them, and how one subscription's lines stay hidden from another.

## Choosing what a user sees

| You set | mitstack asks with | Who sees the lines |
|---|---|---|
| `Config.Logs`, a buffer of the operator's own last 500 lines | A signed `GET /logs` that names no subscription | Every subscription sees the same lines, which can name another org's subscriptions |
| `Config.SubscriptionLogs`, and `logs` under `spec.lifecycle.operations` | A signed `POST /logs` for one subscription | Only that subscription |

You may set both. `handler.New` refuses a function without its operation in the
manifest, and the reverse.

The drawing follows one request for a subscription's lines. It was read from
`handler/logs.go` and `contract/logs_filters.go`.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    actor U as User
    participant M as mitstack
    participant H as handler
    participant B as Your function
    participant S as Your log store
    U->>M: show the lines, with filters
    M->>H: POST /logs, signed
    alt a check or a filter fails
        H-->>M: 401 or 400
    else trusted
        H->>B: the subscription and its filters
        B->>S: read only its own lines
        alt the store answers
            S-->>B: lines
            B-->>H: lines
            H-->>M: lines without secrets
        else the store fails
            S-->>B: an error
            B-->>H: StoreFailed
            H-->>M: 400 or 500, failed at the store
        end
    end
    M-->>U: the lines, or what failed
```

## Returning a subscription's lines

For an app on a Docker host, the kit reads the lines from the host's newest
report:

```go
cfg.SubscriptionLogs = func(ctx context.Context, d contract.Desired) ([]string, error) {
	host := d.Bindings["docker-host"]
	return dockerhost.SubscriptionLogs(ctx, observe.NodeReportsClient{}, d, host["subscriptionId"])
}
```

It returns the last output of the release command and the lines of each container
labelled with this subscription, each led by the container's name, as in
`shop-web | GET / 500`. With no lines, it returns one line that says why.

Any other block writes its own function. It gets the same `contract.Desired` as a
hook, and the handler makes the same trust checks first. It also removes the
request's secrets from every line.

## The filters every block gets

A person can narrow the lines. The handler checks each filter before your
function runs, and answers 400 naming a wrong one without repeating its value.

| Filter | What it may hold | When left out |
|---|---|---|
| `since` | An RFC 3339 time, at most 24 hours before `until` | 15 minutes before `until` |
| `until` | An RFC 3339 time, not later than now | Now |
| `contains` | At most 256 characters, with no line break, control character or invisible character | No text match |
| `limit` | A whole number from 1 to 1,000 | 1,000 |
| `node` | A node's name, at most 253 characters | Every node |
| `service` | A service that a node runs outside any pod, such as `etcd` or `kernel`. At most 63 lowercase letters, digits and hyphens | Pods and services |

Both times allow five minutes of difference between clocks. Read the filters from
`d.LogsFilters`. `Window(now)` returns the two times and `Lines()` the most lines
to answer, with the defaults filled in. In this example, `ownSelector` and
`readStore` are your own code:

```go
cfg.SubscriptionLogs = func(ctx context.Context, d contract.Desired) ([]string, error) {
	query, ok := ownSelector(d)
	if !ok {
		return nil, nil
	}
	if d.LogsFilters.Contains != "" {
		query += " |= " + strconv.Quote(d.LogsFilters.Contains)
	}
	since, until := d.LogsFilters.Window(time.Now())
	return readStore(ctx, query, since, until, d.LogsFilters.Lines())
}
```

- **Read only the subscription's own lines.** The handler checks a filter's shape,
  not who owns the namespace or pod it names. Answer no lines for a name that is
  not the subscription's, or one user reads another's lines.
- **Quote `contains` for your store.** The handler does not make it safe for a
  query language.
- **Never return more than `Lines()`.** If your store cannot apply `since`, `until`
  or `contains`, you may return the wider set.
- **Apply `node`, `service` and your own filters, or refuse** with
  `handler.Refuse`. The person takes the lines as narrowed.

## Adding filters of your own

Declare each one in the manifest under `spec.lifecycle.logFilters`:

```yaml
logFilters:
  - name: namespace
    description: The Kubernetes namespace whose lines to read.
    pattern: "[a-z0-9]([-a-z0-9]*[a-z0-9])?"
    maxLength: 63
  - name: pod
    description: The Kubernetes pod whose lines to read.
    pattern: "[a-z0-9]([-a-z0-9]*[a-z0-9])?([.][a-z0-9]([-a-z0-9]*[a-z0-9])?)*"
    maxLength: 253
```

| Key | What it may hold |
|---|---|
| `name` | At most 40 lowercase letters, digits and single hyphens, unique, and none of the six above |
| `description` | 10 to 240 characters, shown to the person |
| `pattern` | A Go regular expression of at most 256 characters, which must match the whole value |
| `maxLength` | The most characters a value may have, from 1 to 256 |

All four are required, a manifest lists at most ten filters, and it must list
`logs`. Your function reads a value from `d.LogsFilters.Own()`, a map by name.

Declare every filter you read, `namespace` and `pod` included. With at least one
declared, the handler refuses a filter it does not know. With none declared, it
passes any other filter on unchecked, so read nothing from `Own()` then. A value
that is not text is dropped unseen, and your block would return more lines than
the person asked for. A kit older than v0.117.0 refuses a manifest that has
`logFilters`.

## Reading a node's own lines

A cluster's nodes write lines outside any pod, such as those of etcd. If your
store keeps them, list `log-values` beside `logs`, and set
`Config.SubscriptionLogValues`. Without `log-values`, the handler answers 400 to
`node` and `service`. All filters apply together:

| Filters set | Lines to return |
|---|---|
| `node` | Those of its services and its pods |
| `node` with `namespace` or `pod` | That node's lines of that namespace or pod |
| `service` | That service's lines from every node, and no pod's |
| `node` and `service` | That service's lines from that node |
| `service` with `namespace` or `pod` | None, since a service runs outside any pod |

`SubscriptionLogValues` lists the names a person can choose from. `d.LogValues`
says which, `contract.LogValuesNode` or `contract.LogValuesService`:

```go
cfg.SubscriptionLogValues = func(ctx context.Context, d contract.Desired) ([]string, error) {
	since, until := d.LogsFilters.Window(time.Now())
	read := servicesIn
	if d.LogValues == contract.LogValuesNode {
		read = nodesIn
	}
	values, err := read(ctx, d.SubscriptionID, since, until)
	if err != nil {
		return nil, handler.StoreFailed(fmt.Errorf("listing the %s values in the log store: %w", d.LogValues, err))
	}
	return values, nil
}
```

Return only names from the subscription's own lines in that time. The handler
sorts them, drops repeats and empty names, and keeps the first 1,000. mitstack
sends only `since` and `until` with this request, so you may refuse any other
filter.

## What each failure answers

| Case | Answer |
|---|---|
| A trust check fails | 401, before your function runs |
| A filter is wrong, or `node`, `service` or `log-values` is used without `log-values` in the manifest | 400 |
| Another operation is sent to `/logs`, or one of these two to `/hook` | 400 |
| Your function returns `handler.Refuse` | 400 with its class |
| Your function returns another error, or panics | 500 |
| Your function wraps its error in `handler.StoreFailed` | The same status, with `"failedAt": "store"`, so mitstack tells the person that the log store failed and not the block |
| `POST /logs` with no `Config.SubscriptionLogs` | 405 |
