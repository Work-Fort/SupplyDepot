# Supply Depot

WorkFort Supply Depot is the Go backend for quota, usage and account selection. It replaces `allot-hub`.

It answers `allot-hub`'s routes (`workfort.allot.v1`) as `allot-hub` 0.38 does, so its clients need no change.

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
| `GET /ui/health` | no | a `workfort.common.v1.ServiceManifest` for Pylon: `267` (up, no UI) or `503` |
| `GET /metrics` | no | Prometheus metrics; each pool's series only for a caller who may read the pools |
| `POST /v1/ingest` | yes | stores a machine's messages, readings and limits; there is no separate route for readings |
| `GET /v1/pools` | yes | what is left in each account, and which to use |
| `GET /v1/status?provider=&account=` | yes | an account's use by window and project, `allTime` totals included |
| `GET /v1/budget?provider=&account=` | yes | whether work may start; also takes `project`, `priority` and `group` |
| `POST /v1/select` | yes | candidate accounts, best first |
| anything else under `/v1/` | yes | `401` without a valid sign-in, else `404` |

Health, budgets and selections never read the whole history. Recent usage is kept in memory, and each question first
reads what was pushed since the last one. Only `/v1/status` adds up everything there is.

A sign-in is one of these:

- **An access key** (`--bind`, `--port`), sent as `Authorization: Bearer alk_…`. It may do everything.

- **A client certificate** (`--mtls-addr`), which may do what the policy says: `usage:push`, `usage:read`,
  `readings:push` or `*`. Without a policy that is nothing. It must chain to `--mtls-client-ca` and have the DNS name
  `<name>.<mtls-san-suffix>`; the caller is then `mtls:<name>`. The common name is not used. This listener needs a
  certificate for every request, health included. Renewed certificate files are picked up without a restart.
- **An OIDC access token** (`--bind`, `--port`), sent as `Authorization: Bearer <JWT>` and signed with RS256 or ES256. The
  caller is `user:<sub>`, who may read `/v1/pools` only. Keys are fetched in the background. While they are missing the answer is `503` with
  `Retry-After: 1`. This listener speaks plain HTTP, so put a TLS proxy in front of it.

A super admin may do everything with either of the last two.

## Moving from allot-hub

```sh
allot hub backup hub.db
supply-depot import-hub hub.db --db /data/supply-depot.db
```

This copies usage, access keys, budgets, the policy and the other settings of an `allot-hub` 0.38 database into an empty
one. Do it while the service is stopped. It is also the only way to set keys, budgets and the policy so far.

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
| `bootstrap-admin` | | first super admins, as `user:<sub>` or `mtls:<name>` |
| `log-level` | `info` | `debug`, `info`, `warn` or `error` |

`bootstrap-admin` is imported once per database. After that the grants in the database count, and changing the setting
has no effect.

## Development

`mise run ci` runs what CI runs: `lint`, `test` (with the race detector, and a load test without it) and
`build:release`.

`TestParity` replays what a real `allot-hub` was asked and wants the same answers. `test/parity/record.py` records more
of these fixtures, all from made-up usage. `SUPPLY_DEPOT_PARITY=DIR` runs the test on the ones in `DIR` instead.

- `internal/domain`: types and ports; imports nothing else from here
- `internal/app`: use cases, written against the ports
- `internal/infra`: adapters (`sqlite`, `oidc`, `mtls`, `httpapi`)
- `cmd/supply-depot`: wires them together

Schema changes are new files in `internal/infra/sqlite/migrations`, applied at start.

## License

Licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE).
