import {
  ControlPlaneApiError,
  FULL_USER_NAMESPACE,
  SessionExpiredError,
  type UserMeResponse,
} from "@agent-farm/core";
import { AlertTriangle, Copy, KeyRound, Monitor, Moon, Plug, Sun } from "lucide-react";
import { useState } from "react";
import { controlPlaneClient } from "../hooks/useControlPlane.ts";

export type ThemePreference = "system" | "light" | "dark";

interface SettingsViewProps {
  dataMode?: "live" | "demo";
  user?: UserMeResponse | null;
  isUserLoading?: boolean;
  onSessionExpired?: () => void;
  quotaUsed: number;
  terminatingCount: number;
  quotaLimit: number;
  themePref: ThemePreference;
  onThemeChange: (pref: ThemePreference) => void;
  onOpenOnboarding: () => void;
  onNotify: (message: string, tone?: "info" | "error") => void;
}

function parseKeyValueLines(
  raw: string
): { credentials: Record<string, string>; error?: undefined } | { credentials?: undefined; error: string } {
  const lines = raw.split(/\r?\n/);
  const credentials: Record<string, string> = {};
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith("#")) continue;
    const eqIndex = line.indexOf("=");
    if (eqIndex <= 0) {
      return { error: `Line ${i + 1} must be in KEY=VALUE format.` };
    }
    const key = line.slice(0, eqIndex).trim();
    const value = line.slice(eqIndex + 1);
    if (!key) {
      return { error: `Line ${i + 1} has an empty credential key.` };
    }
    credentials[key] = value;
  }
  if (Object.keys(credentials).length === 0) {
    return { error: "Enter at least one KEY=VALUE credential line." };
  }
  return { credentials };
}

export function SettingsView({
  dataMode = "demo",
  user = null,
  isUserLoading = false,
  onSessionExpired,
  quotaUsed,
  terminatingCount,
  quotaLimit,
  themePref,
  onThemeChange,
  onOpenOnboarding,
  onNotify,
}: SettingsViewProps) {
  const isLive = dataMode === "live";

  const [projectID, setProjectID] = useState("");
  const [credentialsJSON, setCredentialsJSON] = useState("");
  const [savingCreds, setSavingCreds] = useState(false);
  const [credError, setCredError] = useState<string | null>(null);

  const [mcpInput, setMcpInput] = useState("");
  const [savingMcp, setSavingMcp] = useState(false);
  const [mcpError, setMcpError] = useState<string | null>(null);
  const [mcpSavedPath, setMcpSavedPath] = useState<string | null>(null);

  const displayIdentity = isLive
    ? user
      ? `${user.subject}${user.email ? ` · ${user.email}` : ""}`
      : isUserLoading
        ? "Loading…"
        : "Not onboarded yet"
    : "okta|alex · alex@company.com";
  const displayTeam = isLive ? (user?.team || "—") : "eng";
  const displayNamespace = isLive ? (user?.namespace ?? "") : FULL_USER_NAMESPACE;

  const copyNamespace = async () => {
    if (!displayNamespace) return;
    try {
      await navigator.clipboard.writeText(displayNamespace);
      onNotify(`Copied namespace ${displayNamespace}`);
    } catch {
      onNotify("Clipboard unavailable; select and copy the namespace manually", "error");
    }
  };

  const handleSaveCredentials = async (e: React.FormEvent) => {
    e.preventDefault();
    if (savingCreds) return;

    const trimmedProjectID = projectID.trim();
    const trimmedJSON = credentialsJSON.trim();

    if (!trimmedProjectID) {
      const msg = "Project ID is required.";
      setCredError(msg);
      onNotify(msg, "error");
      return;
    }
    if (!trimmedJSON) {
      const msg = "Credentials JSON is required.";
      setCredError(msg);
      onNotify(msg, "error");
      return;
    }

    let parsed: unknown;
    try {
      parsed = JSON.parse(trimmedJSON);
    } catch {
      const msg = "Credentials JSON must be a valid JSON object.";
      setCredError(msg);
      onNotify(msg, "error");
      return;
    }
    if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) {
      const msg = "Credentials JSON must be a valid JSON object.";
      setCredError(msg);
      onNotify(msg, "error");
      return;
    }

    setCredError(null);

    if (isLive) {
      setSavingCreds(true);
      try {
        await controlPlaneClient.setUserCredentials(trimmedProjectID, trimmedJSON);
        setCredentialsJSON("");
        onNotify("Saved user-credentials secret — clears BackendAuthExpired on next reconcile");
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          onSessionExpired?.();
        } else {
          const msg =
            err instanceof Error ? err.message : "Failed to save user credentials.";
          setCredError(msg);
          onNotify(msg, "error");
        }
      } finally {
        setSavingCreds(false);
      }
      return;
    }

    setSavingCreds(true);
    window.setTimeout(() => {
      setSavingCreds(false);
      setCredentialsJSON("");
      onNotify(
        `Updated user-credentials for project ${trimmedProjectID} (demo) — clears BackendAuthExpired on next reconcile`
      );
    }, 250);
  };

  const handleSaveMcpCredentials = async (e: React.FormEvent) => {
    e.preventDefault();
    if (savingMcp) return;

    const parsed = parseKeyValueLines(mcpInput);
    if (parsed.error || !parsed.credentials) {
      const msg = parsed.error ?? "Invalid MCP credentials input.";
      setMcpError(msg);
      onNotify(msg, "error");
      return;
    }

    setMcpError(null);
    setMcpSavedPath(null);

    if (isLive) {
      setSavingMcp(true);
      try {
        const res = await controlPlaneClient.writeMCPCredentials(parsed.credentials);
        setMcpInput("");
        setMcpSavedPath(res.backendPath);
        onNotify(`Saved MCP credentials to ${res.backendPath}`);
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          onSessionExpired?.();
        } else if (
          err instanceof ControlPlaneApiError &&
          err.status === 412 &&
          err.message.toLowerCase().includes("secrets writer")
        ) {
          const msg =
            "MCP secret backend is not configured on this control plane (HTTP 412). Contact a platform admin to configure SecretsWriter.";
          setMcpError(msg);
          onNotify(msg, "error");
        } else {
          const msg =
            err instanceof Error ? err.message : "Failed to save MCP credentials.";
          setMcpError(msg);
          onNotify(msg, "error");
        }
      } finally {
        setSavingMcp(false);
      }
      return;
    }

    setSavingMcp(true);
    window.setTimeout(() => {
      setSavingMcp(false);
      setMcpInput("");
      const demoPath = `teams/eng/users/${FULL_USER_NAMESPACE.replace(/^u-/, "")}/mcp`;
      setMcpSavedPath(demoPath);
      onNotify(`Saved MCP credentials to ${demoPath} (demo)`);
    }, 250);
  };

  return (
    <section
      aria-label="Namespace and Account Settings"
      className="flex flex-1 flex-col gap-6 bg-card p-4 lg:p-6"
    >
      <div className="border-b border-border pb-4">
        <h1 className="text-xl font-semibold tracking-tight text-foreground">
          Settings &amp; Namespace
        </h1>
        <p className="mt-1 text-xs text-muted-foreground">
          Okta identity, namespace quota accounting, per-user <code>UserCredentials</code> and MCP secret configuration, and theme preference.
        </p>
      </div>

      <div className="grid max-w-3xl gap-6">
        {/* Namespace & Quota */}
        <div className="grid gap-3 rounded-lg border border-border p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-[15px] font-semibold text-foreground">
              Identity &amp; Namespace
            </h2>
            <button
              type="button"
              onClick={onOpenOnboarding}
              className="h-7 cursor-pointer rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
            >
              Inspect Onboarding Status
            </button>
          </div>
          <dl className="grid gap-3 text-xs sm:grid-cols-2">
            <div>
              <dt className="text-muted-foreground">Okta Subject &amp; Email</dt>
              <dd className="mt-0.5 break-all font-mono text-[13px] text-foreground">
                {displayIdentity}
              </dd>
            </div>
            <div>
              <dt className="text-muted-foreground">Team</dt>
              <dd className="mt-0.5 font-mono text-[13px] text-foreground">{displayTeam}</dd>
            </div>
            <div className="sm:col-span-2">
              <dt className="text-muted-foreground">User Namespace (u-&lt;32-hex&gt;)</dt>
              <dd className="mt-1 flex flex-wrap items-center gap-2">
                <code className="break-all font-mono text-[13px] text-foreground">
                  {displayNamespace || "—"}
                </code>
                {displayNamespace ? (
                  <button
                    type="button"
                    onClick={() => void copyNamespace()}
                    className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-input bg-card px-2 text-xs font-medium hover:bg-muted"
                  >
                    <Copy className="h-3 w-3" aria-hidden="true" />
                    <span>Copy</span>
                  </button>
                ) : null}
              </dd>
            </div>
            <div className="sm:col-span-2">
              <dt className="text-muted-foreground">
                Namespace ResourceQuota (<code>count/kennels.control-plane.agentfarm.dev</code>)
              </dt>
              <dd className="mt-0.5 font-mono text-[13px] tabular-nums text-foreground">
                {quotaUsed} / {quotaLimit} used ({Math.max(0, quotaUsed - terminatingCount)} active + {terminatingCount} terminating)
              </dd>
            </div>
          </dl>
        </div>

        {/* UserCredentials Secret Store Configuration */}
        <form
          onSubmit={(e) => void handleSaveCredentials(e)}
          className="grid gap-3 rounded-lg border border-border p-4"
        >
          <div className="flex items-center gap-2">
            <KeyRound className="h-4 w-4 text-muted-foreground" aria-hidden="true" />
            <h2 className="text-[15px] font-semibold text-foreground">
              UserCredentials Secret Store (<code>user-credentials</code>)
            </h2>
          </div>
          <p className="text-xs leading-relaxed text-muted-foreground">
            Upserts the per-user Kubernetes Secret (<code>projectID</code> and <code>secret-access-credentials</code>) read by your namespace&apos;s <code>SecretStore</code>. Re-authenticate here if a sandbox reports <code>BackendAuthExpired</code>.
          </p>

          <div
            role="note"
            className="flex items-start gap-2 rounded-md border border-status-provisioning-border bg-status-provisioning-bg px-3 py-2 text-xs text-status-provisioning"
          >
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
            <span>
              <strong>Security notice:</strong> Credentials are sent directly over HTTPS to <code>POST /v1/users/credentials</code>, cleared from this form on save, and never persisted in browser storage.
            </span>
          </div>

          <div className="grid gap-3">
            <div className="grid gap-1">
              <label htmlFor="cred-project-id" className="text-xs font-medium">
                Project ID (<code>projectID</code>)
              </label>
              <input
                id="cred-project-id"
                type="text"
                value={projectID}
                onChange={(e) => setProjectID(e.target.value)}
                placeholder="my-gcp-project"
                autoComplete="off"
                className="h-8 rounded-md border border-input bg-card px-2.5 font-mono text-[13px]"
              />
            </div>
            <div className="grid gap-1">
              <label htmlFor="cred-json" className="text-xs font-medium">
                Credentials JSON (<code>credentialsJSON</code>)
              </label>
              <textarea
                id="cred-json"
                rows={5}
                value={credentialsJSON}
                onChange={(e) => setCredentialsJSON(e.target.value)}
                placeholder={'{\n  "type": "service_account",\n  "project_id": "..."\n}'}
                autoComplete="off"
                spellCheck={false}
                className="rounded-md border border-input bg-card p-2.5 font-mono text-[13px] leading-snug text-foreground"
              />
            </div>
          </div>

          {credError ? (
            <div
              role="alert"
              className="rounded-md border border-status-failed-border bg-status-failed-bg px-3 py-2 text-xs text-status-failed"
            >
              {credError}
            </div>
          ) : null}

          <div className="flex justify-end">
            <button
              type="submit"
              disabled={savingCreds}
              className="h-8 cursor-pointer rounded-md bg-primary px-3 text-[13px] font-medium text-primary-foreground hover:bg-primary-hover disabled:cursor-not-allowed disabled:opacity-60"
            >
              {savingCreds ? "Saving…" : "Save User Credentials"}
            </button>
          </div>
        </form>

        {/* MCP Credentials Backend Writer */}
        <form
          onSubmit={(e) => void handleSaveMcpCredentials(e)}
          className="grid gap-3 rounded-lg border border-border p-4"
        >
          <div className="flex items-center gap-2">
            <Plug className="h-4 w-4 text-muted-foreground" aria-hidden="true" />
            <h2 className="text-[15px] font-semibold text-foreground">
              MCP Credentials
            </h2>
          </div>
          <p className="text-xs leading-relaxed text-muted-foreground">
            Write per-user MCP server credentials via <code>POST /v1/users/credentials/mcp</code>. Enter one <code>KEY=VALUE</code> pair per line; blank lines and <code>#</code> comments are ignored.
          </p>

          <div className="grid gap-1">
            <label htmlFor="mcp-credentials" className="text-xs font-medium">
              MCP Credential Pairs (<code>KEY=VALUE</code> per line)
            </label>
            <textarea
              id="mcp-credentials"
              rows={4}
              value={mcpInput}
              onChange={(e) => setMcpInput(e.target.value)}
              placeholder={"GITHUB_TOKEN=ghp_...\nLINEAR_API_KEY=lin_api_..."}
              autoComplete="off"
              spellCheck={false}
              className="rounded-md border border-input bg-card p-2.5 font-mono text-[13px] leading-snug text-foreground"
            />
          </div>

          {mcpError ? (
            <div
              role="alert"
              className="rounded-md border border-status-failed-border bg-status-failed-bg px-3 py-2 text-xs text-status-failed"
            >
              {mcpError}
            </div>
          ) : null}

          {mcpSavedPath ? (
            <div
              role="status"
              className="rounded-md border border-status-ready-border bg-status-ready-bg px-3 py-2 text-xs text-status-ready"
            >
              Saved MCP credentials to <code className="font-mono">{mcpSavedPath}</code>.
            </div>
          ) : null}

          <div className="flex justify-end">
            <button
              type="submit"
              disabled={savingMcp}
              className="h-8 cursor-pointer rounded-md bg-primary px-3 text-[13px] font-medium text-primary-foreground hover:bg-primary-hover disabled:cursor-not-allowed disabled:opacity-60"
            >
              {savingMcp ? "Saving…" : "Save MCP Credentials"}
            </button>
          </div>
        </form>

        {/* Appearance / Theme Preference */}
        <div className="grid gap-3 rounded-lg border border-border p-4">
          <h2 className="text-[15px] font-semibold text-foreground">Appearance</h2>
          <p className="text-xs text-muted-foreground">
            First-class WCAG 2.1 AA Light and Dark themes. Defaults to your operating system preference with zero white flash.
          </p>
          <div className="flex flex-wrap gap-2" role="group" aria-label="Color theme preference">
            {(
              [
                { id: "system", label: "System", Icon: Monitor },
                { id: "light", label: "Light", Icon: Sun },
                { id: "dark", label: "Dark", Icon: Moon },
              ] as const
            ).map(({ id, label, Icon }) => (
              <button
                key={id}
                type="button"
                aria-pressed={themePref === id}
                onClick={() => onThemeChange(id)}
                className={`inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-md border px-3 text-xs font-medium ${
                  themePref === id
                    ? "border-primary bg-primary text-primary-foreground"
                    : "border-input bg-card text-foreground hover:bg-muted"
                }`}
              >
                <Icon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>{label}</span>
              </button>
            ))}
          </div>
        </div>
      </div>
    </section>
  );
}
