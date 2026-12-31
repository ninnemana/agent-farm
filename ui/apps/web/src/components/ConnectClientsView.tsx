import {
  buildBrowserBootstrapUrl,
  formatScopedHandle,
  normalizeKennelPhase,
  SessionExpiredError,
  tokenStore,
  type MintedToken,
  type Sandbox,
} from "@agent-farm/core";
import { ArrowLeft, Copy, Terminal } from "lucide-react";
import { useState } from "react";
import { controlPlaneClient } from "../hooks/useControlPlane.ts";
import { PhaseBadge } from "./PhaseBadge.tsx";

type ClientTarget = "browser" | "zed" | "claude-code" | "vscode" | "cursor" | "curl";

interface ConnectClientsViewProps {
  sandbox: Sandbox;
  dataMode?: "live" | "demo";
  onSessionExpired?: () => void;
  onBack: () => void;
  onNotify: (message: string, tone?: "info" | "error") => void;
}

const ROUTER_BASE = "https://sandbox-router.internal.agentfarm.dev";

function formatBootstrapUrlFromResponse(
  browserURL: string | undefined,
  entry: MintedToken
): string {
  const trimmed = browserURL?.trim();
  if (!trimmed) {
    return buildBrowserBootstrapUrl(ROUTER_BASE, entry);
  }
  const base = trimmed.replace(/\/+$/, "");
  return `${base}/${entry.launchPort}/?token=${encodeURIComponent(entry.token)}`;
}

export function ConnectClientsView({
  sandbox,
  dataMode = "demo",
  onSessionExpired,
  onBack,
  onNotify,
}: ConnectClientsViewProps) {
  const phase = normalizeKennelPhase(sandbox.rawPhase, sandbox.deletionTimestamp);
  const [target, setTarget] = useState<ClientTarget>("browser");
  const [port, setPort] = useState(7681);
  const [routeMethod, setRouteMethod] = useState("POST");
  const [routePath, setRoutePath] = useState("/v1/chat/completions");
  const [isMinting, setIsMinting] = useState(false);
  const [mintError, setMintError] = useState<string | null>(null);
  const [mintedUrl, setMintedUrl] = useState<string | null>(() => {
    const existing = tokenStore.get(sandbox.namespace, sandbox.id);
    return existing ? formatBootstrapUrlFromResponse(existing.browserURL, existing) : null;
  });

  const apiUrl = `${ROUTER_BASE}/sandbox/${sandbox.namespace}/${sandbox.id}/${port}/`;

  const handleMintBrowser = async () => {
    if (isMinting) return;

    if (dataMode === "live") {
      setIsMinting(true);
      setMintError(null);
      try {
        const resp = await controlPlaneClient.mintToken({
          namespace: sandbox.namespace,
          kennelName: sandbox.id,
        });
        const entry: MintedToken = {
          token: resp.token,
          namespace: sandbox.namespace,
          sandboxId: sandbox.id,
          launchPort: port,
          expiresAtUnix: resp.expiresAtUnix,
          scope: "browser-session",
          browserURL: resp.browserURL,
        };
        tokenStore.set(entry);
        setMintedUrl(formatBootstrapUrlFromResponse(resp.browserURL, entry));
        onNotify(`Minted sandbox-scoped browser token (MintToken port=0) for ${sandbox.id}`);
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          onSessionExpired?.();
        } else {
          const msg =
            err instanceof Error ? err.message : "Failed to mint browser session token";
          setMintError(msg);
          onNotify(msg, "error");
        }
      } finally {
        setIsMinting(false);
      }
      return;
    }

    const entry: MintedToken = {
      token: `v2.k1.${sandbox.id}.${Math.random().toString(36).slice(2, 10)}`,
      namespace: sandbox.namespace,
      sandboxId: sandbox.id,
      launchPort: port,
      expiresAtUnix: Math.floor(Date.now() / 1000) + 900,
      scope: "browser-session",
    };
    tokenStore.set(entry);
    setMintedUrl(buildBrowserBootstrapUrl(ROUTER_BASE, entry));
    onNotify(`Minted sandbox-scoped browser token (MintToken port=0) for ${sandbox.id}`);
  };

  const snippetByTarget: Record<Exclude<ClientTarget, "browser">, string> = {
    zed: JSON.stringify(
      {
        agent_servers: {
          [`agent-farm-${sandbox.id}`]: {
            command: "agent-farm",
            args: ["connect", sandbox.id, "--port", String(port)],
          },
        },
      },
      null,
      2
    ),
    "claude-code": `agent-farm connect ${sandbox.id} --port ${port} --client claude-code`,
    vscode: `code --remote ssh-remote+${sandbox.id}.agentfarm.internal /workspace`,
    cursor: `cursor --remote ssh-remote+${sandbox.id}.agentfarm.internal /workspace`,
    curl: [
      `# 1. Mint a route-scoped token (requires port, method, and path):`,
      `TOKEN=$(curl -sS -X POST /v1/tokens/mint \\`,
      `  -H "Authorization: Bearer $OKTA_TOKEN" \\`,
      `  -d '{"namespace":"${sandbox.namespace}","kennelName":"${sandbox.id}","port":${port},"method":"${routeMethod}","path":"${routePath}"}' | jq -r .token)`,
      ``,
      `# 2. Call the sandbox router directly:`,
      `curl -X ${routeMethod} "${apiUrl.replace(/\/$/, "")}${routePath}" \\`,
      `  -H "Authorization: Bearer $TOKEN"`,
    ].join("\n"),
  };

  const copyText = async (value: string, label: string) => {
    try {
      await navigator.clipboard.writeText(value);
      onNotify(`Copied ${label}`);
    } catch {
      onNotify(`Clipboard unavailable; copy ${label} manually`, "error");
    }
  };

  return (
    <section aria-label={`Connect clients to ${sandbox.id}`} className="flex flex-1 flex-col gap-5 bg-card p-4 lg:p-6">
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border pb-4">
        <div className="flex items-center gap-3">
          <button
            type="button"
            onClick={onBack}
            className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
          >
            <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
            <span>Sandboxes</span>
          </button>
          <div>
            <div className="flex items-center gap-2">
              <h1 className="text-xl font-semibold tracking-tight text-foreground">
                Connect Clients — {sandbox.id}
              </h1>
              <PhaseBadge phase={phase} />
            </div>
            <p className="font-mono text-xs text-muted-foreground">
              {formatScopedHandle(sandbox)} · Router address: {sandbox.namespace}/{sandbox.id}
            </p>
          </div>
        </div>
      </div>

      <div className="flex flex-wrap items-end gap-3 rounded-md border border-border bg-surface-chrome p-3">
        <div className="min-w-0 flex-1">
          <span className="block text-xs font-medium text-muted-foreground">
            Token-Free Base Router URL
          </span>
          <code className="block truncate font-mono text-[13px] text-foreground">{apiUrl}</code>
        </div>
        <div className="grid gap-1">
          <label htmlFor="connect-port" className="text-xs font-medium text-muted-foreground">
            Target Port
          </label>
          <select
            id="connect-port"
            value={port}
            onChange={(e) => setPort(Number(e.target.value))}
            className="h-8 rounded-md border border-input bg-card px-2 font-mono text-xs"
          >
            <option value={7681}>7681 (default terminal)</option>
            <option value={8080}>8080 (agent HTTP)</option>
            <option value={8888}>8888 (notebook)</option>
          </select>
        </div>
        <button
          type="button"
          onClick={() => void copyText(apiUrl, "base router URL")}
          className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-md border border-input bg-card px-2.5 text-xs font-medium hover:bg-muted"
        >
          <Copy className="h-3.5 w-3.5" aria-hidden="true" />
          <span>Copy URL</span>
        </button>
      </div>

      <div className="flex flex-wrap gap-1.5" role="tablist" aria-label="Client targets">
        {(
          [
            { id: "browser", label: "Browser Session" },
            { id: "zed", label: "Zed" },
            { id: "claude-code", label: "Claude Code" },
            { id: "vscode", label: "VS Code" },
            { id: "cursor", label: "Cursor" },
            { id: "curl", label: "curl (Route-Scoped)" },
          ] as const
        ).map((tab) => (
          <button
            key={tab.id}
            type="button"
            role="tab"
            aria-selected={target === tab.id}
            onClick={() => setTarget(tab.id)}
            className={`inline-flex h-8 cursor-pointer items-center rounded-md border px-3 text-xs font-medium ${
              target === tab.id
                ? "border-primary bg-primary text-primary-foreground"
                : "border-input bg-card text-foreground hover:bg-muted"
            }`}
          >
            {tab.label}
          </button>
        ))}
      </div>

      {target === "browser" ? (
        <div className="grid max-w-2xl gap-3 rounded-lg border border-border p-4">
          <h2 className="text-[15px] font-semibold text-foreground">
            Browser Session Bootstrap (?token= Cookie Exchange)
          </h2>
          <p className="text-xs leading-relaxed text-muted-foreground">
            Calls <code>MintToken(namespace, kennelName, port=0, method=&quot;&quot;, path=&quot;&quot;)</code> to issue a short-lived Ed25519 Scoped-Token v2. The sandbox router exchanges <code>?token=</code> for an HTTP-only session cookie. Tokens stay strictly in memory and are cleared on page reload.
          </p>
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              disabled={phase !== "ready" || isMinting}
              onClick={() => void handleMintBrowser()}
              className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-md bg-primary px-3 text-[13px] font-medium text-primary-foreground hover:bg-primary-hover disabled:cursor-not-allowed disabled:opacity-50"
            >
              <Terminal className="h-3.5 w-3.5" aria-hidden="true" />
              <span>{isMinting ? "Minting…" : "Mint Browser Session Token"}</span>
            </button>
            {phase !== "ready" ? (
              <span className="text-xs text-muted-foreground">
                Requires Ready phase (current: {sandbox.rawPhase}).
              </span>
            ) : null}
          </div>
          {mintError ? (
            <div
              role="alert"
              className="rounded-md border border-status-failed-border bg-status-failed-bg px-3 py-2 text-xs text-status-failed"
            >
              {mintError}
            </div>
          ) : null}
          {mintedUrl ? (
            <div className="grid gap-2 rounded-md border border-status-ready-border bg-status-ready-bg p-3 text-xs text-status-ready">
              <div className="font-semibold">Ephemeral session URL ready (in-memory only · 15m TTL)</div>
              <code className="break-all font-mono text-[13px]">{mintedUrl}</code>
              <div>
                <button
                  type="button"
                  onClick={() => void copyText(mintedUrl, "ephemeral browser URL")}
                  className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
                >
                  <Copy className="h-3 w-3" aria-hidden="true" />
                  <span>Copy Bootstrap URL</span>
                </button>
              </div>
            </div>
          ) : null}
        </div>
      ) : (
        <div className="grid max-w-3xl gap-3">
          {target === "curl" ? (
            <div className="flex flex-wrap gap-3">
              <div className="grid gap-1">
                <label htmlFor="route-method" className="text-xs font-medium">Method</label>
                <select
                  id="route-method"
                  value={routeMethod}
                  onChange={(e) => setRouteMethod(e.target.value)}
                  className="h-8 rounded-md border border-input bg-card px-2 font-mono text-xs"
                >
                  <option value="GET">GET</option>
                  <option value="POST">POST</option>
                  <option value="PUT">PUT</option>
                </select>
              </div>
              <div className="grid flex-1 gap-1">
                <label htmlFor="route-path" className="text-xs font-medium">Scoped Path</label>
                <input
                  id="route-path"
                  type="text"
                  value={routePath}
                  onChange={(e) => setRoutePath(e.target.value)}
                  className="h-8 rounded-md border border-input bg-card px-2.5 font-mono text-[13px]"
                />
              </div>
            </div>
          ) : null}
          <div className="overflow-hidden rounded-md border border-border bg-surface-chrome">
            <div className="flex items-center justify-between border-b border-border px-3 py-1.5 text-xs text-muted-foreground">
              <span className="font-mono">{target}</span>
              <button
                type="button"
                onClick={() => void copyText(snippetByTarget[target], `${target} snippet`)}
                className="inline-flex h-6 cursor-pointer items-center gap-1 rounded px-2 text-xs font-medium text-foreground hover:bg-muted"
              >
                <Copy className="h-3 w-3" aria-hidden="true" />
                <span>Copy</span>
              </button>
            </div>
            <pre className="overflow-x-auto p-3 font-mono text-[13px] leading-snug text-foreground">
              <code>{snippetByTarget[target]}</code>
            </pre>
          </div>
        </div>
      )}
    </section>
  );
}
