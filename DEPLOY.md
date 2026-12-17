# Deploy engram

This guide explains how to deploy `engramd` on NixOS with a reverse proxy, TLS termination, and bearer token authentication.
A reverse proxy is a web server that accepts client requests and forwards them to a backend service.
TLS termination means that the reverse proxy decrypts HTTPS traffic before it forwards plain HTTP requests to `engramd`.

## Architecture

```text
+-----------------------+      HTTPS (TLS 1.2 / 1.3)      +-----------------------------+
| Client host           | ------------------------------> | Server host (port 443)      |
| engram (CLI)          |  Authorization: Bearer <token>  | Nginx reverse proxy         |
| ENGRAM_URL            |     over LAN or private VPN     | ACME TLS + IP allowlist     |
| ENGRAM_TOKEN(_FILE)   |                                 | client_max_body_size 16m    |
+-----------------------+                                 +--------------+--------------+
                                                                         |
                                                                         | HTTP (127.0.0.1:8420)
                                                                         v
                                                          +--------------+--------------+
                                                          | engramd (systemd service)   |
                                                          | LoadCredential token rules  |
                                                          | SQLite database (WAL mode)  |
                                                          +-----------------------------+
```

`engramd` listens on loopback, which is the local network interface that only the same host reaches.
The `engram` client refuses plain HTTP on any non-loopback host unless you pass `--allow-insecure` or set `ENGRAM_ALLOW_INSECURE=1`.
The client requires TLS 1.2 or higher and does not follow HTTP redirects, so clients must use `https://` directly.
Every API endpoint except `GET /healthz` requires a bearer token, which is a secret key in the `Authorization` header.
`engramd` fails closed if no token rules exist, so the server refuses to start without authentication.

## Prerequisites

Prepare these items before you start the deployment:

- A NixOS server host that runs `engramd` and Nginx.
- A domain name such as `engram.example.com` with DNS records that point to the server.
- A secret manager such as `agenix` or `sops-nix`, or root-owned secret files outside `/nix/store`.
- Firewall rules that open TCP port `443` and keep port `8420` closed to other hosts.

For a private deployment, point external or VPN DNS records to the VPN address of the server (for example a Tailscale IPv4 and IPv6 address).
On a local network, add an internal DNS record that points to the LAN address of the server so local clients connect directly.

## Create the secret key and token rules

`engramd` authenticates requests with static bearer tokens, not HTTP Basic Auth.
The server compares every incoming token in constant time against token rules from `--tokens-file` (`ENGRAM_TOKENS_FILE`) or `--tokens` (`ENGRAM_TOKENS`).
Each rule grants access to one or more namespaces, which are isolated memory stores with slash-separated paths such as `/default` or `/repo/app`.

```text
# Full access to every namespace
<admin-secret-key>

# Scoped access on path segment boundaries
<scoped-secret-key>:/work,/repo/app
```

A bare secret key grants access to `/` and every namespace under it.
A secret key followed by a colon and comma-separated prefixes restricts access to those prefixes on path segment boundaries.
For example, `/work` matches `/work` and `/work/bot`, and it does not match `/worker`.
Secret keys must not contain spaces, tabs, newlines, or colons, because `engramd` splits each rule at the first colon.

1. On an admin workstation, generate a 32-byte hexadecimal secret key.

```sh
openssl rand -hex 32
```

2. Write your token rules into an encrypted file such as `secrets/engram-tokens.age` with `agenix`.
3. If you use `agenix`, add the server host key and admin key to `secrets/secrets.nix`.
4. On the server host, declare the `agenix` secret with root-only read permissions.

```nix
age.secrets.engram-tokens = {
  file = ../../secrets/engram-tokens.age;
  owner = "root";
  group = "root";
  mode = "0400";
};
```

5. Make sure that the secret file path is an absolute path outside `/nix/store`.

`services.engram` rejects any path inside `/nix/store`.
`services.engram` passes `tokensFile` to systemd with `LoadCredential`.
Systemd reads the file as `root` before the service starts and mounts it privately for `engramd` at `%d/tokens`.
A `sops-nix` secret at `/run/secrets/engram-tokens` or a manual `0400` file at `/etc/engram/tokens` works in the same way.

## Configure the NixOS server

1. In your system `flake.nix`, add `engram` as a flake input with your repository URL.

```nix
inputs.engram = {
  url = "github:example/engram";
  inputs.nixpkgs.follows = "nixpkgs";
};
```

2. In your server host configuration, import `inputs.engram.nixosModules.server`.
3. Enable `services.engram` on loopback and set `tokensFile` to the secret path.

```nix
{ config, inputs, ... }:
{
  imports = [
    inputs.engram.nixosModules.server
  ];

  services.engram = {
    enable = true;
    listenAddress = "127.0.0.1:8420";
    tokensFile = config.age.secrets.engram-tokens.path;
  };
}
```

4. If a reverse proxy runs on the same host, keep `services.engram.openFirewall` at `false`.

| Attribute | Default | Purpose |
|---|---|---|
| `listenAddress` | `"127.0.0.1:8420"` | TCP address and port for `engramd`. |
| `dbPath` | `"/var/lib/engram/engram.db"` | Path to the SQLite database file. |
| `tokensFile` | `null` | Token rules file outside `/nix/store`, loaded through `LoadCredential`. |
| `environmentFile` | `null` | Optional systemd `EnvironmentFile` outside `/nix/store` for `ENGRAM_*` variables. |
| `maxImportBytes` | `16777216` | Maximum request body size in bytes for `/v1/import` (16 MiB). |
| `tls.certFile` | `null` | Optional PEM certificate path for direct HTTPS without a proxy. |
| `tls.keyFile` | `null` | Optional PEM private key path outside `/nix/store` for direct HTTPS. |
| `openFirewall` | `false` | Open the configured TCP port in the NixOS firewall. |

`services.engram` requires `tokensFile`, `environmentFile`, or both.
Standard API endpoints accept request bodies up to 1 MiB, and `/v1/import` accepts up to `maxImportBytes` (16 MiB by default).

### Store the database outside `/var/lib/engram`

By default, `services.engram` runs with `DynamicUser = true` and stores its SQLite files in `/var/lib/engram`.
Systemd manages ownership of `/var/lib/engram` automatically across restarts.
If you put `dbPath` outside `/var/lib/engram`, a dynamic user ID does not match the directory owner after a restart.
This happens when you place the database on a separate disk or ZFS dataset.
`services.engram` adds `ReadWritePaths` for the parent directory of `dbPath` automatically, so you only need a static user and a directory rule.

1. In your server host configuration, define a static `engram` system user and group.
2. Add a `systemd.tmpfiles.rules` entry that creates the data directory with mode `0750`.
3. Set `services.engram.dbPath` to the database file inside that directory.
4. Disable `DynamicUser` on `systemd.services.engram` and set `User` and `Group` to `engram`.

```nix
{ config, lib, ... }:
{
  services.engram = {
    enable = true;
    listenAddress = "127.0.0.1:8420";
    dbPath = "/srv/engram/engram.db";
    tokensFile = config.age.secrets.engram-tokens.path;
  };

  users.users.engram = {
    isSystemUser = true;
    group = "engram";
  };
  users.groups.engram = { };

  systemd.tmpfiles.rules = [
    "d /srv/engram 0750 engram engram - -"
  ];

  systemd.services.engram.serviceConfig = {
    DynamicUser = lib.mkForce false;
    User = "engram";
    Group = "engram";
  };
}
```

## Configure TLS termination with Nginx

Nginx terminates TLS on TCP port `443` and forwards requests to `engramd` on `127.0.0.1:8420`.
ACME is an automatic protocol that requests and renews TLS certificates from Let's Encrypt.
A DNS-01 challenge proves domain ownership through DNS records, so the server obtains valid TLS certificates without public access to port `80`.
Setting `client_max_body_size 16m;` matches the default 16 MiB `maxImportBytes` limit in `engramd`, because Nginx defaults to 1 MiB.

1. In your server host configuration, open TCP port `443` and add the Nginx and ACME configuration below.

```nix
{ config, ... }:
{
  networking.firewall.allowedTCPPorts = [ 443 ];

  services.nginx = {
    enable = true;
    recommendedGzipSettings = true;
    recommendedOptimisation = true;
    recommendedProxySettings = true;
    recommendedTlsSettings = true;
    sslProtocols = "TLSv1.3";

    virtualHosts."engram.example.com" = {
      forceSSL = true;
      enableACME = true;
      acmeRoot = null;
      http2 = true;
      extraConfig = ''
        allow 192.168.1.0/24;
        allow 100.64.0.0/10;
        allow fd7a:115c:a1e0::/48;
        deny all;
      '';
      locations."/" = {
        proxyPass = "http://${config.services.engram.listenAddress}";
        extraConfig = ''
          client_max_body_size 16m;
        '';
      };
    };
  };

  age.secrets.acme-dns = {
    file = ../../secrets/acme-dns.age;
    owner = "root";
    group = "acme";
    mode = "0440";
  };

  security.acme = {
    acceptTerms = true;
    defaults.email = "admin@example.com";
    certs."engram.example.com" = {
      dnsProvider = "cloudflare";
      environmentFile = config.age.secrets.acme-dns.path;
    };
  };
}
```

2. Replace `engram.example.com` and `admin@example.com` with your domain name and ACME email address.
3. Replace `192.168.1.0/24` with your LAN subnet.
4. If clients do not use Tailscale, remove the `100.64.0.0/10` and `fd7a:115c:a1e0::/48` lines.
5. Replace `cloudflare` with the DNS provider name for lego.
6. Put the DNS provider API credentials in `secrets/acme-dns.age`.
7. If you increase `services.engram.maxImportBytes`, increase `client_max_body_size` to match it.

If the server is public and uses HTTP-01 ACME, open TCP port `80` and remove `acmeRoot = null;`.
Also remove `dnsProvider`, `environmentFile`, and the `allow` and `deny` lines.
Do not add HTTP redirects on `/v1/` paths.
The `engram` client refuses redirects and fails the request.

### Alternative: Caddy or direct TLS

You can use Caddy instead of Nginx for automatic TLS termination on a public host.
Caddy requests and renews TLS certificates automatically when TCP ports `80` and `443` are open.

```nix
services.caddy = {
  enable = true;
  virtualHosts."engram.example.com".extraConfig = ''
    reverse_proxy 127.0.0.1:8420
  '';
};
```

You can also serve HTTPS directly from `engramd` without a reverse proxy by setting both `services.engram.tls.certFile` and `services.engram.tls.keyFile`.
You must set both attributes together, and `tls.keyFile` must live outside `/nix/store`.
`engramd` enforces TLS 1.2 or higher on direct HTTPS connections.
`engramd` loads the certificate and private key only when the process starts, so you must restart `engram.service` after each certificate renewal.
With direct TLS, bind `services.engram.listenAddress` to a reachable address and set `services.engram.openFirewall = true;`.

## Configure clients

Every client needs `ENGRAM_URL` and a bearer token from `ENGRAM_TOKEN` or `ENGRAM_TOKEN_FILE`.
`programs.engram` wraps the `engram` binary with `--set-default`, so non-login agent processes receive defaults while environment variables and CLI flags override them.
If you omit `namespace`, `engram` uses `/default`.
When you want to limit access to specific namespaces, issue a scoped token for automated agents or project hosts.

### NixOS or Home Manager with a token file

Do not put `:prefix` rules or `ENGRAM_TOKEN=` in the client token file.
`engram` sends the trimmed file contents as the bearer token.

1. On each client host, save the raw secret key in a user-readable file outside `/nix/store` with mode `0400`.
2. Import `inputs.engram.nixosModules.client` in NixOS or `inputs.engram.homeManagerModules.default` in Home Manager.
3. Enable `programs.engram` with your server URL and token file path.

```nix
programs.engram = {
  enable = true;
  url = "https://engram.example.com";
  tokenFile = "/run/secrets/engram-token";
};
```

`programs.engram.tokenFile` must be an absolute path outside `/nix/store`.
Use a secret manager path such as `/run/secrets/engram-token`, or a persistent path such as `/home/<user>/.config/engram/token`.
If a process sets both `ENGRAM_TOKEN` and `ENGRAM_TOKEN_FILE`, `ENGRAM_TOKEN` takes precedence.

### Shared environment file for shells and agent services

You can store `ENGRAM_TOKEN=<your-secret-key>` in an encrypted `KEY=VALUE` environment file instead of setting `programs.engram.tokenFile`.
Export that file in your interactive shell, and pass it through `EnvironmentFile` to any headless agent service.
This pattern lets interactive sessions and background agent services share one secret file.

```nix
# In Home Manager or NixOS
programs.engram = {
  enable = true;
  url = "https://engram.example.com";
};

# In a headless agent systemd service
systemd.services.my-agent = {
  environment.ENGRAM_URL = "https://engram.example.com";
  serviceConfig.EnvironmentFile = [
    config.age.secrets.agent-env.path
  ];
};
```

## Test the deployment

After you rebuild the server and client hosts, run these tests.

1. On the server, make sure that `engram.service` is active.

```sh
systemctl status engram
```

2. On the server, test the loopback health endpoint.

```sh
curl -fsS http://127.0.0.1:8420/healthz
```

The server returns `{"status":"ok"}`.

3. On a client host, test HTTPS through the reverse proxy.

```sh
curl -fsS https://engram.example.com/healthz
```

The server returns `{"status":"ok"}`.

4. On a client host, make sure that the API rejects requests without a bearer token.

```sh
curl -i -X POST https://engram.example.com/v1/ls \
  -H "Content-Type: application/json" \
  -d '{}'
```

The server returns HTTP `401` with `{"code":"unauthorized","message":"Unauthorized."}`.

5. On a client host, run `engram init` to create the default namespace.

```sh
engram init
```

6. On the client host, run `engram wake` and `engram ls` to read the namespace.

```sh
engram wake
engram ls
```

`engram wake` prints `You are awake.`, and `engram ls` prints `/default`.

## Deploy without NixOS

On a non-NixOS Linux host, build static Go binaries with `CGO_ENABLED=0` and run `engramd` behind Nginx or Caddy.

1. In this repository, build the server and client binaries.

```sh
CGO_ENABLED=0 go build -o /usr/local/bin/engramd ./cmd/engramd
CGO_ENABLED=0 go build -o /usr/local/bin/engram ./cmd/engram
```

2. On the server, create `/etc/engram/tokens` with mode `0400` and write your token rules into it.
3. On the server, start `engramd` on loopback with `--tokens-file` and `--db`.

```sh
engramd \
  --listen 127.0.0.1:8420 \
  --db /var/lib/engram/engram.db \
  --tokens-file /etc/engram/tokens
```

4. On the server, configure Nginx or Caddy to terminate TLS and forward requests to `http://127.0.0.1:8420`.
5. Set the proxy request body limit to at least 16 MiB to match `maxImportBytes`.

## Backups

`engramd` opens SQLite in WAL (Write-Ahead Logging) mode, which stores recent changes in sibling `-wal` and `-shm` files.
Do not copy `engram.db` with `cp` while `engramd` runs.
A live copy can miss uncommitted WAL data and corrupt the backup.
If you use a custom `dbPath`, replace `/var/lib/engram/engram.db` with your `dbPath` in the command below.

On the server, run the SQLite `.backup` command to create a consistent online backup:

```sh
sqlite3 /var/lib/engram/engram.db ".backup '/var/backups/engram.db'"
```

## Rotate bearer tokens

`engramd` reads the token rules file only when the process starts.
Keep both the old token and the new token active during rotation so clients stay connected without downtime.
After every client uses the new token, remove the old token rule.

1. On the server, add the new token rule line alongside the old token rule line in the tokens file.
2. On the server, restart `engram.service` so `engramd` loads both tokens.

```sh
systemctl restart engram
```

3. On each client host, replace the old token with the new token.
4. On each client host, run `engram wake` to test the new token.
5. On the server, remove the old token rule line from the tokens file.
6. On the server, restart `engram.service` so `engramd` drops the old token.
