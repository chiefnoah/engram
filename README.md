# engram

Centralized, append-only memory service for AI agents.

Inspired by [OptMem](https://github.com/VictorTaelin/OptMem).

## Architecture

```text
+-------------------+       HTTPS + JSON        +----------------------+
| engram (CLI)      | ------------------------> | Edge proxy (TLS)     |
| ENGRAM_URL        |  Authorization: Bearer    +----------+-----------+
| ENGRAM_TOKEN      |                                      | HTTP (loopback)
| ENGRAM_NAMESPACE  |                                      v
+-------------------+                           +----------+-----------+
                                                | engramd (server)     |
                                                | core + SQLite (WAL)  |
                                                +----------------------+
```

`engramd` stores all namespaces, append-only memory logs, summary trees, and size knobs in one SQLite database.
`engram` sends authenticated JSON requests over HTTPS and keeps no local store.

## Client (`engram`)

### Environment variables

| Variable | Description |
|---|---|
| `ENGRAM_URL` | Base server URL, for example `https://engram.example.com`. |
| `ENGRAM_TOKEN` | Bearer token for API authentication. |
| `ENGRAM_TOKEN_FILE` | Path to a file that holds the bearer token. |
| `ENGRAM_NAMESPACE` | Namespace path (default `/default`). |
| `ENGRAM_ALLOW_INSECURE` | Set `1` to allow plain HTTP on non-loopback hosts. |

Global flags override environment variables: `--url`, `--token`, `--token-file`, `--namespace` (`-n`), `--allow-insecure`.
Plain HTTP works on loopback hosts (`127.0.0.1`, `localhost`, `::1`).
Non-loopback hosts require `https://` unless you pass `--allow-insecure`.

### Commands

| Command | Purpose |
|---|---|
| `engram init` | Create the namespace and print the agent setup block. |
| `engram wake [part [T]]` | Read the memory context. Run first in every session. |
| `engram note "<text>"` | Record one memory line (at most 280 bytes). |
| `engram nap [lo-hi "<text>"]` | Inspect or submit pending tree compressions. |
| `engram recall <regex>` | Search every memory in the namespace with RE2 regex. |
| `engram zoom <lo>-<hi>` | Open one summary block into its two halves. |
| `engram forget <lo>-<hi>` | Drop a bad summary and all ancestors built from it. |
| `engram config [NAME=VALUE ...]` | Show or change namespace size knobs. Empty value resets the default. |
| `engram import <file>` | Bulk-load dated memories (`YYYY-MM-DD <text>`). |
| `engram ls [prefix]` | List namespaces under `prefix` (default `/`), one path per line. |
| `engram rm <namespace>` | Delete one exact namespace permanently. Requires `--yes-really-delete`. |

Without `--yes-really-delete`, `engram rm <namespace>` prints a warning to stdout and makes no change.
Pass `--yes-really-delete` to remove one exact namespace and all of its memories, summaries, and configuration permanently.
Agents must never delete a namespace.

## Namespaces and Tokens

Namespaces look like canonical POSIX paths such as `/personal/main` or `/org/team/bot-1`.
Each path segment allows letters, digits, `.`, `_`, and `-`.
Each namespace owns an isolated log, summary tree, and size configuration.

Token rules live in `ENGRAM_TOKENS` (separated by `;` or newlines) or in `ENGRAM_TOKENS_FILE` (one rule per line, `#` starts a comment).

```text
# Full access to every namespace
admin-secret-token

# Scoped access on path segment boundaries (/work matches /work and /work/bot, not /worker)
work-secret-token:/work,/shared/docs
```

## Server (`engramd`)

| Flag | Environment variable | Default | Purpose |
|---|---|---|---|
| `--listen` | `ENGRAM_LISTEN` | `127.0.0.1:8420` | TCP listen address. |
| `--db` | `ENGRAM_DB` | `engram.db` | SQLite database file path. |
| `--tokens` | `ENGRAM_TOKENS` | empty | Inline token rules. |
| `--tokens-file` | `ENGRAM_TOKENS_FILE` | empty | Path to token rules file. |
| `--tls-cert` | `ENGRAM_TLS_CERT` | empty | Optional TLS certificate PEM path. |
| `--tls-key` | `ENGRAM_TLS_KEY` | empty | Optional TLS private key PEM path. |
| `--max-import-bytes` | `ENGRAM_MAX_IMPORT_BYTES` | `16777216` | Maximum `/v1/import` body size in bytes. |

`engramd` fails closed if no token rules exist.
Set both `--tls-cert` and `--tls-key` for direct HTTPS, or terminate TLS at an edge proxy in front of `127.0.0.1:8420`.
`GET /healthz` returns `200 OK` without authentication for proxy health checks.
Read [DEPLOY.md](DEPLOY.md) for deployment instructions.

## Nix Packages and Modules

Flake outputs:

- `packages.<system>.engram`: client binary.
- `packages.<system>.engramd`: server binary.
- `packages.<system>.default`: both binaries.
- `nixosModules.server`: `services.engram` systemd server module.
- `nixosModules.client`: `programs.engram` system client module.
- `nixosModules.default`: imports both `nixosModules.server` and `nixosModules.client`.
- `homeManagerModules.client` / `homeManagerModules.default`: `programs.engram` Home Manager module.

### NixOS server and client

Import `nixosModules.default` (or `nixosModules.server` and `nixosModules.client` separately):

```nix
{
  services.engram = {
    enable = true;
    listenAddress = "127.0.0.1:8420";
    tokensFile = "/run/secrets/engram-tokens";
  };

  programs.engram = {
    enable = true;
    url = "https://engram.example.com";
    namespace = "/personal/main";
    tokenFile = "/run/secrets/engram-token";
  };

  services.caddy.virtualHosts."engram.example.com".extraConfig = ''
    reverse_proxy 127.0.0.1:8420
  '';
}
```

`services.engram` runs under `DynamicUser = true`, stores SQLite files in `/var/lib/engram`, and loads `tokensFile` through systemd `LoadCredential`.
`programs.engram` wraps `engram` with `--set-default` environment variables so non-login agent processes receive defaults while shell variables and flags still override them.

### Home Manager client

Import `homeManagerModules.default`:

```nix
{
  programs.engram = {
    enable = true;
    url = "https://engram.example.com";
    namespace = "/personal/main";
    tokenFile = "/run/secrets/engram-token";
  };
}
```

## Build and Test

Run tests:

```sh
go test -race ./...
```

Build packages and verify modules with Nix:

```sh
nix flake check
nix build .#engram
nix build .#engramd
```
