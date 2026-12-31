import {
  INITIAL_API_KEYS,
  SessionExpiredError,
  type ApiKeySummary,
} from "@agent-farm/core";
import { AlertTriangle, Copy, KeyRound, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { controlPlaneClient, useApiKeysQuery } from "../hooks/useControlPlane.ts";

interface ApiKeysViewProps {
  dataMode?: "live" | "demo";
  onSessionExpired?: () => void;
  onNotify: (message: string, tone?: "info" | "error") => void;
}

export function ApiKeysView({
  dataMode = "demo",
  onSessionExpired,
  onNotify,
}: ApiKeysViewProps) {
  const [localKeys, setLocalKeys] = useState<ApiKeySummary[]>(INITIAL_API_KEYS);
  const {
    keys: liveKeys,
    isLoading: isLoadingKeys,
    error: liveKeysError,
    refetch: refetchKeys,
  } = useApiKeysQuery(dataMode === "live", onSessionExpired);
  const keys = dataMode === "live" ? (liveKeys ?? []) : localKeys;
  const liveLoadError =
    dataMode === "live" && liveKeysError && !(liveKeysError instanceof SessionExpiredError)
      ? liveKeysError
      : null;

  const [newKeyName, setNewKeyName] = useState("");
  const [showCreate, setShowCreate] = useState(false);
  const [isCreating, setIsCreating] = useState(false);
  const [isRevoking, setIsRevoking] = useState(false);
  const [revealedSecret, setRevealedSecret] = useState<{
    name: string;
    secret: string;
  } | null>(null);
  const [revokingKey, setRevokingKey] = useState<ApiKeySummary | null>(null);

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    if (isCreating) return;
    const trimmed = newKeyName.trim();
    if (!trimmed) {
      onNotify("Enter a descriptive name for the API key", "error");
      return;
    }

    if (dataMode === "live") {
      setIsCreating(true);
      try {
        const res = await controlPlaneClient.createApiKey(trimmed);
        setNewKeyName("");
        setShowCreate(false);
        setRevealedSecret({ name: res.key.name, secret: res.secret });
        onNotify(`Created API key "${res.key.name}" (secret shown once)`);
        void refetchKeys();
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          onSessionExpired?.();
        } else {
          onNotify(err instanceof Error ? err.message : "Failed to create API key", "error");
        }
      } finally {
        setIsCreating(false);
      }
      return;
    }

    const rand = Math.random().toString(36).slice(2) + Math.random().toString(36).slice(2);
    const secret = `af_k_${rand.slice(0, 28)}`;
    const entry: ApiKeySummary = {
      id: `key-${Date.now()}`,
      name: trimmed,
      prefix: `${secret.slice(0, 9)}…`,
      createdAt: "2026-12-30",
      lastUsed: "Never",
    };
    setLocalKeys((prev) => [entry, ...prev]);
    setNewKeyName("");
    setShowCreate(false);
    setRevealedSecret({ name: entry.name, secret });
    onNotify(`Created API key "${entry.name}" (secret shown once)`);
  };

  const handleRevoke = async (target: ApiKeySummary) => {
    if (isRevoking) return;
    if (dataMode === "live") {
      setIsRevoking(true);
      try {
        await controlPlaneClient.deleteApiKey(target.id);
        onNotify(`Revoked API key "${target.name}"`);
        setRevokingKey(null);
        void refetchKeys();
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          onSessionExpired?.();
        } else {
          onNotify(err instanceof Error ? err.message : "Failed to revoke API key", "error");
        }
      } finally {
        setIsRevoking(false);
      }
      return;
    }
    setLocalKeys((prev) => prev.filter((k) => k.id !== target.id));
    onNotify(`Revoked API key "${target.name}"`);
    setRevokingKey(null);
  };

  const copySecret = async (secret: string) => {
    try {
      await navigator.clipboard.writeText(secret);
      onNotify("Copied API key secret to clipboard");
    } catch {
      onNotify("Clipboard unavailable; select and copy the key manually", "error");
    }
  };

  return (
    <section aria-label="API Keys" className="flex flex-1 flex-col gap-5 bg-card p-4 lg:p-6">
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border pb-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight text-foreground">
            API Keys (/v1)
          </h1>
          <p className="text-xs text-muted-foreground">
            Personal bearer keys for <code>/v1/models</code>, <code>/v1/chat/completions</code>, and <code>/v1/messages</code>. Distinct from operator-managed per-sandbox GatewayKeys.
          </p>
        </div>
        <button
          type="button"
          onClick={() => setShowCreate(true)}
          className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-md bg-primary px-3 text-[13px] font-medium text-primary-foreground hover:bg-primary-hover"
        >
          <Plus className="h-3.5 w-3.5" aria-hidden="true" />
          <span>Create API Key</span>
        </button>
      </div>

      {showCreate ? (
        <form
          onSubmit={handleCreate}
          className="grid max-w-lg gap-3 rounded-lg border border-border bg-surface-chrome p-4"
        >
          <h2 className="text-sm font-semibold text-foreground">Create Personal API Key</h2>
          <div className="grid gap-1">
            <label htmlFor="api-key-name" className="text-xs font-medium">
              Key Name
            </label>
            <input
              id="api-key-name"
              type="text"
              value={newKeyName}
              onChange={(e) => setNewKeyName(e.target.value)}
              placeholder="e.g. Claude Code Laptop"
              className="h-8 rounded-md border border-input bg-card px-2.5 text-sm"
            />
          </div>
          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => setShowCreate(false)}
              className="h-8 cursor-pointer rounded-md border border-input bg-card px-3 text-xs font-medium hover:bg-muted"
            >
              Cancel
            </button>
            <button
              type="submit"
              disabled={isCreating}
              className="h-8 cursor-pointer rounded-md bg-primary px-3 text-xs font-medium text-primary-foreground hover:bg-primary-hover disabled:cursor-not-allowed disabled:opacity-60"
            >
              {isCreating ? "Generating…" : "Generate Key"}
            </button>
          </div>
        </form>
      ) : null}

      {/* One-time secret reveal dialog (never stored in browser storage) */}
      {revealedSecret ? (
        <div
          role="dialog"
          aria-modal="true"
          aria-labelledby="reveal-secret-title"
          className="grid max-w-xl gap-3 rounded-lg border border-status-provisioning-border bg-status-provisioning-bg p-4 text-xs text-status-provisioning"
        >
          <div className="flex items-center gap-2 font-semibold">
            <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
            <h2 id="reveal-secret-title">Copy your new API key now — it will not be shown again</h2>
          </div>
          <p>
            Key <strong>{revealedSecret.name}</strong> is stored only as a hash on the server and is never persisted in browser storage.
          </p>
          <div className="flex flex-wrap items-center gap-2 rounded-md border border-border bg-card p-2.5 text-foreground">
            <code className="flex-1 break-all font-mono text-[13px]">{revealedSecret.secret}</code>
            <button
              type="button"
              onClick={() => void copySecret(revealedSecret.secret)}
              className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-input bg-card px-2.5 text-xs font-medium hover:bg-muted"
            >
              <Copy className="h-3 w-3" aria-hidden="true" />
              <span>Copy Secret</span>
            </button>
          </div>
          <div className="flex justify-end">
            <button
              type="button"
              onClick={() => setRevealedSecret(null)}
              className="h-8 cursor-pointer rounded-md bg-primary px-3 text-xs font-medium text-primary-foreground hover:bg-primary-hover"
            >
              I&apos;ve Saved This Key
            </button>
          </div>
        </div>
      ) : null}

      {revokingKey ? (
        <div
          role="dialog"
          aria-modal="true"
          aria-labelledby="revoke-key-title"
          className="grid max-w-lg gap-3 rounded-lg border border-status-failed-border bg-card p-4 text-xs"
        >
          <h2 id="revoke-key-title" className="text-sm font-semibold text-foreground">
            Revoke &ldquo;{revokingKey.name}&rdquo;?
          </h2>
          <p className="text-muted-foreground">
            Active <code>/v1</code> clients using <code className="font-mono">{revokingKey.prefix}</code> will immediately receive <code>401 Unauthorized</code>.
          </p>
          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => setRevokingKey(null)}
              className="h-8 cursor-pointer rounded-md border border-input bg-card px-3 text-xs font-medium hover:bg-muted"
            >
              Cancel
            </button>
            <button
              type="button"
              disabled={isRevoking}
              onClick={() => void handleRevoke(revokingKey)}
              className="h-8 cursor-pointer rounded-md bg-destructive px-3 text-xs font-medium text-destructive-foreground hover:bg-destructive-hover disabled:cursor-not-allowed disabled:opacity-60"
            >
              {isRevoking ? "Revoking…" : "Revoke Key"}
            </button>
          </div>
        </div>
      ) : null}

      {liveLoadError ? (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-status-failed-border bg-status-failed-bg p-3.5 text-xs text-status-failed"
        >
          <div className="flex items-center gap-2 font-medium">
            <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
            <span>
              Failed to load API keys:{" "}
              {liveLoadError instanceof Error
                ? liveLoadError.message
                : "Control plane request failed."}
            </span>
          </div>
          <button
            type="button"
            onClick={() => void refetchKeys()}
            className="inline-flex h-7 cursor-pointer items-center rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
          >
            Retry
          </button>
        </div>
      ) : null}

      {isLoadingKeys ? (
        <div
          role="status"
          aria-busy="true"
          className="grid gap-2 rounded-lg border border-border p-6"
        >
          <span className="sr-only">Loading API keys</span>
          <div className="h-4 w-40 rounded bg-muted" aria-hidden="true" />
          <div className="h-10 w-full rounded bg-muted" aria-hidden="true" />
        </div>
      ) : keys.length === 0 ? (
        liveLoadError ? null : (
          <div className="grid justify-items-center gap-2 rounded-lg border border-dashed border-border-strong p-8 text-center">
            <KeyRound className="h-5 w-5 text-muted-foreground" aria-hidden="true" />
            <p className="text-sm font-medium text-foreground">No API keys yet</p>
            <p className="max-w-sm text-xs text-muted-foreground">
              Create a personal key to connect external OpenAI/Anthropic-compatible clients to your sandboxes.
            </p>
          </div>
        )
      ) : (
        <div className="overflow-x-auto rounded-md border border-border">
          <table className="w-full border-collapse text-left">
            <caption className="sr-only">Personal /v1 API keys</caption>
            <thead>
              <tr className="border-b border-border bg-muted text-xs font-medium text-muted-foreground">
                <th scope="col" className="px-3 py-2">Name</th>
                <th scope="col" className="px-3 py-2">Prefix</th>
                <th scope="col" className="px-3 py-2">Created</th>
                <th scope="col" className="px-3 py-2">Last Used</th>
                <th scope="col" className="px-3 py-2">Actions</th>
              </tr>
            </thead>
            <tbody>
              {keys.map((k) => (
                <tr key={k.id} className="border-t border-border first:border-t-0 hover:bg-muted">
                  <th scope="row" className="px-3 py-2.5 text-sm font-medium text-foreground">
                    {k.name}
                  </th>
                  <td className="px-3 py-2.5 font-mono text-[13px] text-muted-foreground">{k.prefix}</td>
                  <td className="px-3 py-2.5 font-mono text-xs tabular-nums text-muted-foreground">{k.createdAt}</td>
                  <td className="px-3 py-2.5 text-xs tabular-nums text-muted-foreground">{k.lastUsed || "Never"}</td>
                  <td className="px-3 py-2.5">
                    <button
                      type="button"
                      onClick={() => setRevokingKey(k)}
                      aria-label={`Revoke API key ${k.name}`}
                      className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-status-failed bg-card px-2 text-xs font-medium text-status-failed hover:bg-status-failed-bg"
                    >
                      <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                      <span>Revoke</span>
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
