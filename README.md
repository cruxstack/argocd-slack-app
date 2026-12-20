# argocd-slack-app

A Slack app for [Argo CD](https://argo-cd.readthedocs.io/), run on AWS Lambda,
that posts one message per deploy and one per incident and edits it as things
change, so the channel stays readable.

## Features

- One message per deploy and per incident, edited in place as it changes
- Quiet by default: incidents wait out a grace period and flaps reuse a message
- Reasons, not just status: crash loops, image pull errors, failed hooks, HPAs
- Deploy progress with pod counts, duration, commit, author, PR and image
- Mute an app, cluster or environment from Slack, up to a week or until healthy
- A summary of failing apps when a cluster joins, and a digest of long outages
- Read-only EKS access, with no changes to Argo CD and nothing in the cluster
- A setup page that creates the Slack app and keeps its credentials in SSM

## How it works

```text
EventBridge (every minute) ─▶ Lambda ─▶ EKS API (list, then watch for 55 s) per cluster
                                │  ├─▶ DynamoDB (app state, mutes, lease)
                                │  └─▶ Slack Web API (post, update, thread replies)
Slack (buttons, /argocd, App Home) ─▶ API Gateway ─▶ Lambda (signature checked)
Browser (/setup, OAuth install)    ─▶ API Gateway ─▶ Lambda ─▶ SSM Parameter Store
```

Each minute the function takes a DynamoDB lease, lists every Application in
each enabled cluster and watches them until just before the next run, so
changes reach Slack within seconds. A state machine per app decides what to
post:

- Deploy: syncing, rolling out, then healthy, sync failed, or unhealthy and
  later recovered. A rollout still progressing after 15 minutes shows as
  stalled, and a newer sync supersedes it. Degradation during a deploy, or up
  to 10 minutes after it, belongs to the deploy.
- Incident: an app that stays Degraded, Missing or Unknown for 5 minutes (10
  when the only cause is an HPA) opens one message, which is edited with the
  downtime when it recovers. A recovery inside the grace period posts nothing.

State lives in DynamoDB, so a restart never reposts or loses a message. Owners
in the config are mentioned on incidents and failed deploys in environments
named `prod`. A scheduled digest lists anything unhealthy for more than a day.

Messages use the `plan` block for deploy steps and a collapsible `container`
for incident details. If Slack refuses either, the app falls back to section
and context blocks for the rest of the container's life.

## Usage

[terraform-aws-argocd-slack-app](https://github.com/cruxstack/terraform-aws-argocd-slack-app)
deploys the function, its API, schedules and table, and its `cluster-reader`
submodule gives the function read access to each cluster:

```hcl
module "argocd_slack" {
  source = "github.com/cruxstack/terraform-aws-argocd-slack-app?ref=v0.x.x"

  name = "argocd-slack"

  app_config = {
    channel = "C0123456789"
    setup   = { enabled = true } # first deploy only
    clusters = [
      {
        name       = "prod-use1"
        env        = "prod"
        cluster    = "prod-use1"
        role_arn   = module.cluster_reader_prod.role_arn
        argocd_url = "https://argocd.example.com"
      },
    ]
  }

  cluster_role_arns = [module.cluster_reader_prod.role_arn]
}

# in the cluster's account, with a kubernetes provider for that cluster
module "cluster_reader_prod" {
  source = "github.com/cruxstack/terraform-aws-argocd-slack-app//modules/cluster-reader?ref=v0.x.x"

  cluster_name    = "prod-use1"
  lambda_role_arn = module.argocd_slack.role_arn
}
```

The function must reach each cluster's API endpoint, for example from a VPC
with private access. Then open the setup page to create the
[Slack app](#slack-app).

Each [release](https://github.com/cruxstack/argocd-slack-app/releases)
attaches Lambda zips for `amd64` and `arm64`, for the `provided.al2023`
runtime.

## Configuration

The function reads JSON from `ARGOCD_SLACK_CONFIG`, or from the SSM parameter
named by `ARGOCD_SLACK_CONFIG_PARAMETER` when that is empty. The Terraform
module builds it from `app_config`. A minimal config:

```json
{
  "channel": "C0123456789",
  "clusters": [
    {
      "name": "prod-use1",
      "env": "prod",
      "cluster": "prod-cluster",
      "role_arn": "arn:aws:iam::111122223333:role/prod-cluster-argocd-slack",
      "argocd_url": "https://argocd.prod.example.com",
      "enabled": true
    }
  ]
}
```

See [docs/configuration.md](docs/configuration.md) for every field: timing
rules, link templates, annotation names for commit metadata, SCM URLs, owners
and per-cluster settings. Set `dry_run` to log every Slack call instead of
making it. Other environment variables:

| Name                            | Value                                                           |
| ------------------------------- | --------------------------------------------------------------- |
| `ARGOCD_SLACK_CONFIG_PARAMETER` | SSM parameter with the config, for one past Lambda's 4 KB       |
| `SLACK_BOT_TOKEN`               | SSM parameter with the bot token                                |
| `SLACK_SIGNING_SECRET`          | SSM parameter with the signing secret                           |
| `SLACK_CLIENT_ID`               | SSM parameter with the OAuth client ID (installer)              |
| `SLACK_CLIENT_SECRET`           | SSM parameter with the OAuth client secret (installer)          |
| `SLACK_TEAM`                    | SSM parameter with the installed workspace (installer)          |
| `SSM_KMS_KEY_ID`                | KMS key for parameters the installer writes (default `aws/ssm`) |
| `TABLE_NAME`                    | DynamoDB table with string keys `pk` and `sk`, TTL `ttl`        |
| `LOG_LEVEL`                     | `info` (default) or `debug`                                     |

Each SSM parameter is given by ARN or name.

## Slack app

The function takes requests from an API Gateway REST API (payload format 1.0)
or HTTP API (2.0). A REST API's own `execute-api` endpoint keeps the stage in
its URLs, such as `https://abc123.execute-api.us-east-1.amazonaws.com/default`;
a custom domain or an HTTP API's `$default` stage has none.

Turn on the installer (`"setup": {"enabled": true}`) for the first deploy and
open `https://<api-endpoint>/setup`. The page offers two ways to create the
app:

- Paste an app configuration token, from
  [api.slack.com/apps](https://api.slack.com/apps) under "Your App
  Configuration Tokens". The function creates the app from its manifest with
  every URL filled in and saves the signing secret and OAuth client
  credentials. The token is used once and never stored.
- Create it yourself from a link that opens Slack's "Create app" dialog with
  the manifest prefilled, then paste the client ID, client secret and signing
  secret back into the page.

Then click "Install to Slack". Slack's OAuth redirect brings the bot token
back to the function, which saves it with the workspace ID. Invite the bot to
its channels and turn the installer off.

Every credential goes to SSM Parameter Store, never to Terraform state or the
browser. The installer refuses to replace credentials once the app is
installed, and refuses an install into a different workspace. Its forms carry
a CSRF token, and the OAuth callback checks a state cookie.

To set the app up by hand instead, use
[docs/slack-app-manifest.yaml](docs/slack-app-manifest.yaml) and write the SSM
parameters yourself.

`/argocd help` lists the commands. `/argocd demo` plays every message type in
the current channel with made-up apps on a `demo` cluster, each message
updating in place over about two minutes; `/argocd demo incident` plays one
story.

### Icon

[assets/icon.png](assets/icon.png) is the app's icon: a 1024×1024 PNG drawn
from [assets/icon.svg](assets/icon.svg). The installer sets it when you create
the app with a configuration token. Otherwise upload it under "Basic
Information", "Display Information"; the setup page offers it as a download.

## Cluster access

Each cluster needs an IAM role the function can assume, an EKS access entry
for it, and a read-only ClusterRole: get, list and watch on Applications; get
and list on pods, events, Deployments, ReplicaSets, StatefulSets, DaemonSets,
HPAs and Rollouts; get on `pods/log` only where `log_lines` is on. The
module's `cluster-reader` submodule creates all of it.

## Development

```sh
make help           # list targets
make test           # tests with the race detector
make lint           # golangci-lint
make check          # everything CI runs
make build-lambda   # dist/bootstrap, GOARCH=arm64 for arm64
make preview        # the setup page on localhost with mocks (STEP=1|2|3)
make demo-payloads  # every demo message as Block Kit Builder JSON in tmp/demo
```

`make test-live` runs one poll against a real cluster through `kubectl proxy`
and writes the messages it would send to a file. Nothing reaches Slack or AWS:

```sh
kubectl proxy --port 8099 &
LIVE_PROXY=http://127.0.0.1:8099 LIVE_OUT=/tmp/argocd-slack.json make test-live
```

## License

Apache-2.0. See [LICENSE](LICENSE).
