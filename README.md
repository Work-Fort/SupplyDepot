# Supply Depot

WorkFort Supply Depot is the Go backend for quota, usage and account selection. It replaces `allot-hub`.

This version is the foundation: storage, authentication, health, discovery and metrics. The quota API comes next.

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
| `GET /metrics` | no | Prometheus metrics |
| anything else under `/v1/` | yes | `401` without a valid sign-in |

A sign-in is one of these, each on its own listener:

- **A client certificate** (`--mtls-addr`). It must chain to `--mtls-client-ca` and have the DNS name
  `<name>.<mtls-san-suffix>`; the caller is then `mtls:<name>`. The common name is not used. This listener needs a
  certificate for every request, health included. Renewed certificate files are picked up without a restart.
- **An OIDC access token** (`--bind`, `--port`), sent as `Authorization: Bearer <JWT>` and signed with RS256 or ES256. The
  caller is `user:<sub>`. Keys are fetched in the background. While they are missing the answer is `503` with
  `Retry-After: 1`. This listener speaks plain HTTP, so put a TLS proxy in front of it.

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

`mise run ci` runs what CI runs: `lint`, `test` (with the race detector) and `build:release`.

- `internal/domain`: types and ports; imports nothing else from here
- `internal/app`: use cases, written against the ports
- `internal/infra`: adapters (`sqlite`, `oidc`, `mtls`, `httpapi`)
- `cmd/supply-depot`: wires them together

Schema changes are new files in `internal/infra/sqlite/migrations`, applied at start.

## License

Licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE).
