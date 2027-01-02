# Supply Depot

WorkFort Supply Depot is the Go backend for quota, usage and account selection. It replaces `allot-hub`.

It answers `allot-hub`'s routes (`workfort.allot.v1`) as `allot-hub` 0.38 does, so its clients need no change. One thing
differs: a signed-in user sees the pools only if the [policy](#policy) says so.

## Run it

```sh
mise run build:dev
build/supply-depot daemon --db /tmp/depot.db
curl http://127.0.0.1:17300/v1/health   # {"ok":true}
```

The container image is `ghcr.io/work-fort/supply-depot`. It keeps its database in the `/data` volume.

## Endpoints

| Endpoint | Sign-in | Answer |
|---|---|---|
| `GET /v1/health` | no | `200 {"ok":true}`, or `503` when the database doesn't answer |
| `GET /ui/health` | no | a `workfort.common.v1.ServiceManifest` for Pylon: `200`, `267` (up, built without the UI) or `503` |
| `GET /ui/…` | no | the [web UI](#web-ui), which Scope loads |
| `GET /metrics` | no | Prometheus metrics; each pool's series only for a caller who may read the pools |
| `POST /v1/ingest` | yes | stores a machine's messages, readings and limits; there is no separate route for readings |
| `POST /v1/webhooks/adjutant` | certificate | takes in Adjutant's `turn.finished` events; see [Turns](#turns) |
| `GET /v1/pools` | yes | what is left in each account, and which to use |
| `GET /v1/status?provider=&account=` | yes | an account's use by window and project, `allTime` totals included |
| `GET /v1/budget?provider=&account=` | yes | whether work may start; also takes `project`, `priority` and `group` |
| `POST /v1/select` | yes | candidate accounts, best first; one at its limit or with a window used up is held at every priority |
| `GET /v1/reports/usage` | yes | [who used what](#usage-reports), by team, project, board, run, agent, account, model or time |
| `GET`, `PUT /v1/preferences` | yes | the caller's own preferences for the UI; `PUT` replaces them all, and `{}` clears them |
| `GET /v1/commands` | yes | the slash commands that Scope offers, as a `workfort.common.v1.SlashCommandManifest`; any caller may read it |
| `GET /v1/commands/quotas` | yes | the answer to `/quotas`: the pools as Markdown and as meters, in at most 32 KiB; pools that don't fit are counted |
| `/v1/policy/shared` | yes | the policy, as `workfort.policy.v1`: read, replace, validate, evaluate, revisions and rollback |
| anything else under `/v1/` | yes | `401` without a valid sign-in, else `404` |

Health, budgets and selections never read the whole history. Recent usage is kept in memory, and each question first
reads what was pushed since the last one. Only `/v1/status` adds up everything there is, and a usage report reads the
window that it is asked for. Both have connections of their own.

A sign-in is one of these:

- **An access key** (`--bind`, `--port`), sent as `Authorization: Bearer alk_…`. It may do everything
  but read or change the policy and push [trusted limits](#trusted-limits).

- **A client certificate** (`--mtls-addr`), which may do what the policy says. It must chain to `--mtls-client-ca` and have the DNS name
  `<name>.<mtls-san-suffix>`; the caller is then `mtls:<name>`. The common name is not used. This listener needs a
  certificate for every request, health included. Renewed certificate files are picked up without a restart.
- **An OIDC access token** (`--bind`, `--port`), sent as `Authorization: Bearer <JWT>` and signed with RS256 or ES256. The
  caller is `user:<sub>`, who may do what the policy says. Keys are fetched in the background. While they are missing the answer is `503` with
  `Retry-After: 1`. This listener speaks plain HTTP, so put a TLS proxy in front of it.

A super admin may do everything with either of the last two.

## Policy

Who may do what is kept in the database, as numbered revisions, and changes at once without a restart. Without a policy
only access keys and super admins may do anything.

```jsonc
{
  "groups": {"nodes": ["node-*"], "operators": ["ops-agent"]},
  "allot": [
    {"id": "push", "principals": ["group:nodes"], "capabilities": ["usage:push", "readings:push"]},
    {"id": "pools", "principals": ["user:*", "team:moose"], "capabilities": ["pools:read"]},
    {"id": "operate", "principals": ["group:operators"], "capabilities": ["policy:operate"]},
  ],
  // Must hold for a policy to be saved.
  "tests": [{"principal": "node-1", "allow": ["usage:push"], "deny": ["policy:admin"]}],
}
```

| Capability (`allot:` before it is optional) | Allows |
|---|---|
| `usage:push` | `POST /v1/ingest` and `/v1/webhooks/adjutant`; with a certificate or a user's token only as its own machine |
| `readings:push` | plan readings in a push, besides `usage:push` |
| `limits:push` | [trusted limits](#trusted-limits) in a push, and nothing else; doesn't need `usage:push` |
| `pools:read` | `GET /v1/pools`, `GET /v1/commands/quotas` and each pool's metrics |
| `usage:read` | `/v1/status`, `/v1/budget`, `/v1/select`, everyone's usage reports, and `pools:read` |
| `reports:read` | `/v1/reports/usage`, but only of the caller's own Hive teams, and for an agent what it sent with its own certificate; also `/v1/preferences` |
| `policy:read` | reading and evaluating the policy |
| `policy:operate` | every capability except `policy:admin`, those that an upgrade adds included; so any change to the policy but granting or revoking `policy:admin`, and rolling back |
| `policy:admin` | every capability, those that an upgrade adds included; so any change to the policy, `policy:admin` rights included |
| `*` | the same as `policy:admin` |

- A bare name is a certificate's, and so is `*`: every certificate. Users are `user:<sub>`, or `user:*` for all.
- `team:<slug>` is a Hive team, agents and users. It applies while Hive confirmed its members within the last 15 minutes.
- Holders of `policy:operate` can't add, change or remove a rule that grants `policy:admin` (`*` does too), or a group that
  such a rule names, and can't roll back across such a change. That takes `policy:admin` or a super admin.
- A wildcard such as `allot:*:push` doesn't include privileged (`policy:*` and `limits:push`) capabilities; only `*` does.
- A push is refused as a whole, and nothing of it is stored, unless the caller may push every part of it.
- Shared bundles are not supported and are refused.

## Hive

With `hive-url` set, the service asks Hive for its team directory every minute (`GET /v1/directory/teams`, by ETag) and
keeps the last answer. It needs `team:read` there. Teams, projects and agents are matched by their IDs, never by name.

A run belongs to the team, project and board that Flow recorded when it started. Flow's projects are not Hive's, so what
Hive says of an agent is kept apart from that and never fills in for it.

## Turns

Set Adjutant's `ADJUTANT_WEBHOOK_URLS` to `/v1/webhooks/adjutant` on the client-certificate listener. The certificate names
the source. With `webhook-secret-file` set, events must also have a valid `webhook-signature`. An event counts once per
source and `webhook-id`; other event types are answered with `200` and ignored.

A feed is a runtime's use of a provider. Its tokens are counted from one kind of record, whatever comes first:

| Feed | Tokens are counted from |
|---|---|
| `openai-chatgpt` and `agy`, on any runtime | the responses that a scanner pushes to `/v1/ingest` |
| `adjutant-native` with any other provider | its turns |
| everything else, `adjutant-acp` included | the responses |

- The other kind of record is kept, but adds no tokens. A turn without token counts is unknown usage, not 0.
- `anthropic` in an event or a push is stored as `claude`, so that turns and responses of an account stay together.
- Responses, limits and turns keep the agent, Flow run and turn that their sender recorded (`attribution` in a push). What
  is missing stays unknown. A machine may add it later by sending the response again, unless what is known differs.

A machine can report limits only of accounts that it is known to use: from a response it pushed, or, if it pushes with its
certificate, from a turn of the last 24 hours. A limit that comes before either waits without any effect. It applies once
proof comes, and is dropped when the limit ends, after 24 hours at the latest. Sending it again doesn't extend it.

While a limit applies, its account is held at every priority, whatever its readings say. It ends when the plan resets
(`resetsAt`), else at `retryAt`, else 5 hours after it was hit. On `openai-chatgpt` a limit without `resetsAt` lasts 5 hours
at least. A later response, or a later counted turn that ended `ok`, lifts it early; a later reading doesn't.

### Trusted limits

An orchestrator such as Flow learns that an account is at its limit without using it. With `allot:limits:push` it can
report that in the `limits` of `POST /v1/ingest`, and the limit applies at once, without proof of use.

- The capability is for limits only: a push that also has messages or readings needs their capabilities too, else it gets
  `403`. Grant it by its name; `policy:operate` is enough to do so. `policy:operate`, `policy:admin` and `*` include it, so the
  rules here apply to their holders too.
- `machine` is the caller's own name, and may be left out. Any other name gets `403`.
- Each limit has to say when it ends: `resetsAt` if that is after `ts`, else `retryAt`. One without an end, or whose end
  has passed, is counted as `refused`. There is no default of 5 hours, not even on `openai-chatgpt`.
- Sending a limit again, with the same `ts`, `session`, `model` and `code`, is a duplicate. A later end doesn't extend it.

## Usage reports

`GET /v1/reports/usage` takes a `UsageReportRequest` of `workfort.allot.v1` as its query. To go into detail, send a row's
value as a filter with another `group_by`:

```sh
curl -H "Authorization: Bearer $KEY" "http://127.0.0.1:17300/v1/reports/usage?start=2026-12-27T00:00:00Z&end=2026-12-28T00:00:00Z&group_by=USAGE_GROUP_BY_AGENT_ID&flow_team_id=tm_1"
```

- What isn't known is left out, never sent as 0 or as a sum of the rest. So a push that leaves out `cr`, `cw5m` or `cw1h`
  says that it doesn't know them; if it measured none, it has to send 0. Rows from before this was recorded count as
  measured, except for cache writes of 0 on providers other than `claude`.
- Reasoning is known only of [turns](#turns) that count. No sender reports costs so far, so `costs` is always empty.
- Usage without a value for `group_by` is in the `unattributed` row. A caller with `reports:read` never sees usage that
  names none of their teams, not even in the totals. The team is the one that Flow recorded when the run started. The
  exception is what an agent itself sent: that goes by its certificate, never by the `agent_id` that a sender wrote.
- While Hive's teams aren't known, such callers get `503` and not an empty report.
- Usage is stale when nothing that the caller may read came in for 6 hours, or for the `hub.fresh_for_ms` of the
  database's settings.
- Accounts go by their names in the fleet (`hub.aliases`). A page has 100 rows, or up to 500 with `page_size`.

## Web UI

`web/` is a module that Scope loads (`/quotas`): one account's plan and each project's share of it, all pools
(`/quotas/pools`), and usage reports that go from a team down to a run and its models (`/quotas/usage`). The plan needs
`pools:read`, and its projects `usage:read`. It is embedded with `-tags ui`, as `build:release` and the container image do.

```sh
mise run web:build                          # web/dist
cd web && pnpm dev                          # against SUPPLY_DEPOT_URL, http://127.0.0.1:17300 by default
```

"Stale" in it means that the machines sent nothing new. A lost connection to the service is shown apart from that, and
what was last received stays on screen.

In the usage reports, a row's share is of the report's cost where all of it is in one currency, otherwise of its tokens.
A monthly reference target is only shown, and limits nothing. The service keeps each user's own (`/v1/preferences`), and the
UI keeps nothing in the browser. It is compared with the cost of all usage since the start of the calendar month (UTC), whatever the report shows.

## Command line

`supply-depot` can also ask a running service what the [web UI](#web-ui) shows, and more:

| Command | Asks | Shows |
|---|---|---|
| `health` | `/v1/health` | whether the service is up |
| `pools` | `/v1/pools` | what is left in each account; `--search` and `--provider` narrow it |
| `usage` | `/v1/reports/usage` | [who used what](#usage-reports) |
| `status` | `/v1/status` | the use of the account `--provider` `--account`, by window and project |
| `budget` | `/v1/budget` | whether work may start on it; also takes `--project`, `--priority` and `--group` |
| `select` | `/v1/pools`, `/v1/select` | the account to start work on; `--provider` and `--exclude` narrow the choice |

```sh
export SUPPLY_DEPOT_URL=https://depot.example SUPPLY_DEPOT_TOKEN_FILE=~/.depot-token
supply-depot pools --search "claude kim"
supply-depot usage --range 30d --by agent --team tm_1
supply-depot usage --day 2026-12-27 --by hour --provider claude --account kim --all-columns
supply-depot select --provider claude --exclude kim --json
```

- Sign in with `--token`, `--token-file`, or `--client-cert` and `--client-key`. `--ca-cert` adds authorities to trust. Each
  is also an environment variable, such as `SUPPLY_DEPOT_CLIENT_CERT`; `--url` is `SUPPLY_DEPOT_URL`. Flags win.
- `--json` prints the service's answer. With `pools --search` or `--provider` it has only the pools that match.
- `usage` covers the last 7 days by team, unless `--range`, `--day`, or `--start` and `--end` say otherwise. `—` is not known,
  which is not 0.
- `usage --monthly-target 2000` also shows this calendar month's cost (UTC) against that amount in USD. It is only shown:
  the service never learns of it, and it limits nothing.
- `--page-token` needs the same filters and times as the page before. After a `--range`, give the times that were printed as
  `--start` and `--end`.
- A command that gets no answer, or is refused, exits with 1. That work may not start is an answer, and exits with 0.

## Moving from allot-hub

```sh
allot hub backup hub.db
supply-depot import-hub hub.db --db /data/supply-depot.db
```

This copies usage, access keys, budgets, the policy and the other settings of an `allot-hub` 0.38 database into an empty
one. Do it while the service is stopped. It is also the only way to set keys and budgets so far.

The hub's policy becomes the first revision. A `*` in it turns into the three capabilities that the hub had, so nobody
gains the right to change the policy. The hub let every signed-in user see the pools; to keep that, give `user:*` the
capability `pools:read`.

## Settings

Only what the service needs to start is configured here; the rest is kept in the database. Each setting is a flag, an
environment variable (`--mtls-cert` is `SUPPLY_DEPOT_MTLS_CERT`) or a key in `config.yaml`, in that order of precedence.

| Setting | Default | Purpose |
|---|---|---|
| `bind`, `port` | `127.0.0.1`, `17300` | bearer-token listener |
| `db` | `$XDG_STATE_HOME/supply-depot/supply-depot.db` | SQLite database (WAL mode, on a local disk) |
| `mtls-addr` | off | `host:port` of the client-certificate listener; set all `mtls-*` together |
| `mtls-cert`, `mtls-key` | | its server certificate and key |
| `mtls-client-ca` | | authorities that client certificates must chain to |
| `mtls-san-suffix` | | domain of the callers' DNS names |
| `oidc-issuer` | off | exact `iss` of accepted tokens (`https://`, or `http://` on loopback) |
| `oidc-audiences` | | accepted `aud` values; needed with an issuer |
| `oidc-jwks-url` | by discovery | where the issuer's keys are |
| `oidc-ca-cert` | | more authorities for the issuer's HTTPS |
| `hive-url` | off | base URL of Hive (`https://`, or `http://` on loopback) |
| `hive-ca-cert` | | more authorities for Hive's HTTPS |
| `hive-client-cert`, `hive-client-key` | | client certificate to sign in to Hive with; renewed files are picked up |
| `webhook-secret-file` | off | file with the `whsec_…` secrets that webhooks must be signed with, one per line; read at start |
| `bootstrap-admin` | | first super admins, as `user:<sub>` or `mtls:<name>` |
| `log-level` | `info` | `debug`, `info`, `warn` or `error` |

`bootstrap-admin` is imported once per database. After that the grants in the database count, and changing the setting
has no effect.

## Development

`mise run ci` runs what CI runs: `lint`, `test` (with the race detector, and a load test without it), `web:test` and
`build:release`.

`TestParity` replays what a real `allot-hub` was asked and wants the same answers. `test/parity/record.py` records more
of these fixtures, all from made-up usage. `SUPPLY_DEPOT_PARITY=DIR` runs the test on the ones in `DIR` instead.

`cmd/supply-depot/testdata/adjutant` has made-up turns, each as Adjutant's event and as allot's push.

- `internal/domain`: types and ports; imports only the standard library
- `internal/app`: use cases, written against the ports; imports only the standard library and `internal/domain`
- `internal/infra`: adapters (`sqlite`, `oidc`, `mtls`, `hive`, `httpapi`, `policycodec`), none of which imports another
- `web`: the UI, and what embeds it
- `cmd/supply-depot`: wires them together

`TestNothingGoesAroundThePorts` and `depguard` in `.golangci.yml` both hold the code, tests included, to this.

Schema changes are new files in `internal/infra/sqlite/migrations`, applied at start.

## License

Licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE).
