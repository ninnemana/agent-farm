# `agent-farm` CLI

`agent-farm` is the developer CLI for interacting with `sandbox-controlplane` and Kubernetes `Kennel` / `User` resources.

## Environment Variables & Common Flags

All subcommands accept common flags either before or after the subcommand name:

| Flag | Environment Variable | Description |
| --- | --- | --- |
| `--controlplane-url` | `AGENTFARM_CONTROLPLANE_URL` | Base URL for `sandbox-controlplane` (e.g. `https://controlplane.agentfarm.dev`). |
| `--token` | `AGENTFARM_TOKEN` | Bearer token (Okta OIDC JWT or static token) sent to `sandbox-controlplane`. |
| `--kubeconfig` | `KUBECONFIG` | Path to kubeconfig file used for direct Kubernetes API reads (`list`, `why`, `doctor`). |
| `-n`, `--namespace` | — | Target user namespace (`u-<hash>`). |
| `--subject` | — | OIDC subject used to derive the user namespace via `u-<sha256(subject)[:32]>`. |
| `--json` | — | Emit structured JSON output to stdout. |

## Exit Codes

- `0`: Success (in `doctor`, `WARN` checks do not fail the command).
- `1`: Runtime, HTTP, Kubernetes, or `doctor` check failure.
- `2`: Usage or flag validation error.

## Commands

### `login`

Onboards the authenticated user (`POST /v1/users/onboard`), idempotently creating the cluster-scoped `User` CR and returning the user's namespace details.

```bash
export AGENTFARM_CONTROLPLANE_URL="https://controlplane.agentfarm.dev"
export AGENTFARM_TOKEN="<oidc-jwt>"

agent-farm login
agent-farm login --json
```

### `create`

Creates a `Kennel` sandbox (`POST /v1/sandboxes`) and mints an initial sandbox-scoped router token.

By default, the minted router token is redacted as `[REDACTED]` in human-readable output to avoid leaking credentials into terminal logs. Pass `--show-token` or `--json` when you explicitly need the token value.

```bash
agent-farm create \
  --profile claude-default \
  --name dev-box \
  --repo https://github.com/org/repo \
  --git-ref main \
  --mcp github,slack \
  --preset go-dev

# Explicitly reveal the minted router token:
agent-farm create --profile claude-default --name dev-box --show-token
```

Flags:
- `--profile` (required): `SandboxTemplate` profile name.
- `--name` (required): DNS-1123 `Kennel` name.
- `--repo`: Git repository URL.
- `--git-ref`: Branch, tag, or commit ref (requires `--repo`).
- `--mcp`: MCP server names (repeatable or comma-separated).
- `--preset`: Preset IDs (repeatable or comma-separated).
- `--show-token`: Reveal the minted router token in plaintext (default `false`).

### `list`

Reads `KennelList` directly from Kubernetes in the resolved user namespace (`-n` / `--namespace` or `--subject`) and prints an aligned table sorted by name (`NAME`, `PHASE`, `READY`, `MODE`, `EXPIRES`, `API_URL`).

```bash
agent-farm list --subject "okta|alice@example.com"
agent-farm list -n u-0123456789abcdef0123456789abcdef --json
```

### `connect`

Mints a short-lived sandbox-scoped or route-scoped router token (`POST /v1/tokens/mint`) and prints it to stdout.

> **Security note:** `connect`'s primary purpose is outputting a short-lived router token to stdout for shell scripting and client connections. Avoid pasting its output into shared logs, or pass `--show-token=false` to verify connectivity without printing the token.

```bash
# Print full connection details:
agent-farm connect dev-box --subject "okta|alice@example.com"

# Capture only the token for scripting:
TOKEN=$(agent-farm connect dev-box -n u-0123456789abcdef0123456789abcdef --token-only)

# Mint a route-scoped token:
agent-farm connect dev-box -n u-0123456789abcdef0123456789abcdef \
  --port 8080 --method GET --path /api/v1/health
```

Flags:
- `--port`, `--method`, `--path`: All three must be specified together to mint a route-scoped token.
- `--token-only`: Print only the raw token line (cannot be combined with `--json` or `--show-token=false`).
- `--show-token`: Print the token in human output (default `true`).

### `why`

Fetches the target `Kennel` (and best-effort fetches the cluster-scoped `User`) directly from Kubernetes, walks conditions in dependency order (`CredentialsSynced`, `GatewayKeyReady`, `PresetsReady`, `SandboxReady`, `Ready`, `ExpiringSoon`, plus any additional conditions), and highlights the first blocking `False` condition as `Root Cause` (or `Healthy` when `Ready=True`).

```bash
agent-farm why dev-box --subject "okta|alice@example.com"
agent-farm why dev-box -n u-0123456789abcdef0123456789abcdef --json
```

### `doctor`

Checks local and remote environment health and reports `PASS`, `WARN`, or `FAIL` per check:

1. `kubeconfig`: Verifies Kubernetes client configuration and cluster connectivity.
2. `namespace`: Verifies the target namespace exists and is `Active` (when `--namespace` or `--subject` is provided).
3. `user`: Verifies the cluster-scoped `User` CR exists and has `Ready=True` (when `--namespace` or `--subject` is provided).
4. `controlplane-healthz`: Probes `GET <controlplane-url>/healthz` for HTTP 200 (when `--controlplane-url` is provided).
5. `controlplane-readyz`: Probes `GET <controlplane-url>/readyz` for HTTP 200 (when `--controlplane-url` is provided).
6. `auth-token`: Checks whether `--token` / `AGENTFARM_TOKEN` is set (emits `WARN` if unset; never prints the token value).

```bash
agent-farm doctor --subject "okta|alice@example.com"
agent-farm doctor -n u-0123456789abcdef0123456789abcdef --json
```
