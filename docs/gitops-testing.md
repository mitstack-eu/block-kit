# Testing a GitOps block

This page is for the author of a block that
[deploys through GitOps](gitops.md). Your tests run `gitops.Check` against the
fakes in `capabilities/github/gitops/gitopstest`, so they need no cluster and no
GitHub.

| Fake | What it stands for |
|---|---|
| `gitopstest.NewRepository` | The GitOps repository. Commit your files to it with `Commit` |
| `gitopstest.NewNodeReports` | The cluster's node reports |
| `gitopstest.NewNotifications` | Argo CD's notifications. It has none until your test sets one |

## Testing a verdict

This test commits one file and reports its Deployment as `Degraded`:

```go
ctx := context.Background()
path := "apps/app-alpha/deployment.json"
manifest := `{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": "web", "namespace": "app-alpha"}}`
repo := gitopstest.NewRepository()
revision, err := repo.Commit(ctx, "", map[string][]byte{path: []byte(manifest)}, "deploy app-alpha")
if err != nil {
	t.Fatal(err)
}
argo := gitopstest.NewNodeReports()
argo.Applies("sub-cluster", gitopstest.Applied{
	Name:  "app-alpha",
	Repo:  repo,
	Paths: []string{path},
	Set: []gitopstest.Object{{
		Object: gitops.Object{Group: "apps", Kind: "Deployment", Namespace: "app-alpha", Name: "web"},
		Sync:   "Synced", Health: "Degraded", Message: "back-off pulling the image",
	}},
})

out, err := gitops.Check(ctx, gitops.Deployment{
	Repository:    repo,
	Notifications: gitopstest.NewNotifications(),
	NodeReports:   argo,
	Desired:       contract.Desired{VerbAt: time.Now()},
	Application:   "app-alpha",
	Cluster:       "sub-cluster",
	Paths:         []string{path},
}, revision)
```

`out.Verdict` is `gitops.VerdictFailed`, and `out.Detail` names the Deployment
and Argo CD's message.

`Applies` sets what every later report shows:

- An object in your files reads `Synced` and `Healthy` unless `Set` says
  otherwise. `Set` can also add an object no file declares, such as another
  block's.
- An empty `Revision` shows the newest commit, and empty `Paths` show every file.
- The report is dated a minute after the request's `VerbAt`, so it always counts.
  Use `NodeReports.Report` to choose the time yourself.
- Another call for the same name replaces the first, so a test can change the
  state between two checks.

## When your block reads its own part of the report

If your operator also reads another section of the node report, let your own fake
build that section, and let `AddTo` add the Argo CD section. Here the block's
section is `labelled`:

```go
type world struct{ argo *gitopstest.NodeReports }

func (w world) NodeReports(ctx context.Context, d contract.Desired, cluster string) ([]observe.NodeReport, error) {
	madeAt := d.VerbAt.Add(30 * time.Second)
	body, err := json.Marshal(map[string]any{"madeAt": madeAt, "labelled": []any{}})
	if err != nil {
		return nil, err
	}
	return w.argo.AddTo(ctx, d, cluster, []observe.NodeReport{{ReceivedAt: madeAt, Body: body}})
}
```

Hand `world{argo: argo}` to `Check` as its `NodeReports`. Each report keeps its own
time, so one dated before the call still does not count. A report that already has
an `argocd` section keeps it.

If you write a type that embeds `observe.NodeReportsClient` to leave out some
reports, leave them out of both `NewestClusterReports` and `ClusterReports`, since
`Check` calls either.

## Testing against a fake GitHub

If your block reads the repository through GitHub's API, let the fake repository
answer the three questions `Check` asks about its history:

```go
mux := http.NewServeMux()
mux.HandleFunc("GET /repos/{owner}/{repo}/commits/{sha}", repo.ServeGitHubCommit)
mux.HandleFunc("GET /repos/{owner}/{repo}/commits", repo.ServeGitHubList)
mux.HandleFunc("GET /repos/{owner}/{repo}/compare/{basehead}", repo.ServeGitHubCompare)
srv := httptest.NewServer(mux)
t.Cleanup(srv.Close)
github := &gitops.GitHubRepository{Client: ghapi.NewClient(srv.URL, "token", srv.Client()), Repo: "acme/gitops"}
```

Build the `gitops.GitHubRepository` yourself, as here, because
`gitops.NewGitHubRepository` refuses an address on your own machine. Add handlers
of your own for the other requests your block makes, such as reading a file.
`ghapi` is the kit's `capabilities/github/ghapi` package.
