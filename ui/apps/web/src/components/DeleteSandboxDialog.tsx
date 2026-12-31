import { SessionExpiredError, type Sandbox } from "@agent-farm/core";
import { useEffect, useState } from "react";
import { controlPlaneClient } from "../hooks/useControlPlane.ts";

interface DeleteSandboxDialogProps {
  sandbox: Sandbox;
  dataMode?: "live" | "demo";
  isDeleting?: boolean;
  onSessionExpired?: () => void;
  onCancel: () => void;
  onConfirm: (sandbox: Sandbox) => void;
}

export function DeleteSandboxDialog({
  sandbox,
  dataMode = "demo",
  isDeleting = false,
  onSessionExpired,
  onCancel,
  onConfirm,
}: DeleteSandboxDialogProps) {
  const [typed, setTyped] = useState("");
  const [impactedResources, setImpactedResources] = useState<string[] | null>(null);
  const [previewLoading, setPreviewLoading] = useState(dataMode === "live");
  const [previewError, setPreviewError] = useState<string | null>(null);
  const matched = typed.trim() === sandbox.id;

  useEffect(() => {
    if (dataMode !== "live") {
      setImpactedResources(null);
      setPreviewLoading(false);
      setPreviewError(null);
      return;
    }

    let cancelled = false;
    setPreviewLoading(true);
    setPreviewError(null);

    controlPlaneClient
      .deleteSandbox(sandbox.namespace, sandbox.id, { dryRun: true })
      .then((res) => {
        if (!cancelled) {
          setImpactedResources(res.impactedResources ?? []);
        }
      })
      .catch((err: unknown) => {
        if (cancelled) return;
        if (err instanceof SessionExpiredError) {
          onSessionExpired?.();
          setPreviewError("Session expired. Sign in again to preview impacted resources.");
        } else {
          setPreviewError(
            err instanceof Error ? err.message : "Failed to load impacted resources preview."
          );
        }
      })
      .finally(() => {
        if (!cancelled) setPreviewLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [dataMode, sandbox.id, sandbox.namespace, onSessionExpired]);

  return (
    <div
      className="fixed inset-0 z-60 flex items-center justify-center bg-[#090D16]/60 p-4"
      role="dialog"
      aria-modal="true"
      aria-labelledby="delete-sandbox-title"
    >
      <div className="grid w-full max-w-md gap-4 rounded-lg border border-status-failed-border bg-card p-5 shadow-modal">
        <div>
          <h2 id="delete-sandbox-title" className="text-base font-semibold text-foreground">
            Delete Sandbox: <span className="font-mono">{sandbox.id}</span>
          </h2>
          <p className="mt-1 text-xs leading-relaxed text-muted-foreground">
            Owner-only destructive operation. The following resources will be removed (up to 5-minute finalizer window holding 1 quota slot):
          </p>
        </div>

        {dataMode === "live" ? (
          previewLoading ? (
            <p className="text-xs text-muted-foreground" role="status">
              Loading impacted resources from control plane…
            </p>
          ) : previewError ? (
            <p className="rounded-md border border-status-failed-border bg-status-failed-bg px-3 py-2 text-xs text-status-failed" role="alert">
              {previewError}
            </p>
          ) : (
            <ul className="list-disc space-y-1 pl-4 text-xs text-muted-foreground">
              {(impactedResources ?? []).map((resource) => (
                <li key={resource} className="font-mono">
                  {resource}
                </li>
              ))}
              {impactedResources && impactedResources.length === 0 ? (
                <li>No additional dependent resources reported.</li>
              ) : null}
            </ul>
          )
        ) : (
          <ul className="list-disc space-y-1 pl-4 text-xs text-muted-foreground">
            <li>Upstream <code>Sandbox</code> pod &amp; workspace PVC (per <code>deletionPolicy</code>)</li>
            <li>Per-sandbox <code>GatewayKey</code> Secret &amp; <code>llm</code> hash ConfigMap</li>
            <li><code>{sandbox.id}-mcp</code> ExternalSecret &amp; Postgres conversations</li>
            <li className="text-status-failed">
              Control-plane delete also removes the shared backend MCP secret at{" "}
              <code className="font-mono">teams/&lt;team&gt;/users/&lt;hash&gt;/mcp</code>
            </li>
          </ul>
        )}

        <div className="grid gap-1">
          <label htmlFor="delete-sandbox-confirm" className="text-xs font-medium text-foreground">
            Type <code className="font-mono">{sandbox.id}</code> to confirm
          </label>
          <input
            id="delete-sandbox-confirm"
            type="text"
            value={typed}
            onChange={(e) => setTyped(e.target.value)}
            placeholder={sandbox.id}
            disabled={isDeleting}
            autoFocus
            className="h-8 rounded-md border border-input bg-card px-2.5 font-mono text-[13px] text-foreground disabled:opacity-60"
          />
        </div>

        <div className="flex justify-end gap-2">
          <button
            type="button"
            disabled={isDeleting}
            onClick={onCancel}
            className="h-8 cursor-pointer rounded-md border border-input bg-card px-3 text-xs font-medium text-foreground hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
          >
            Cancel
          </button>
          <button
            type="button"
            disabled={!matched || isDeleting}
            onClick={() => onConfirm(sandbox)}
            className="h-8 cursor-pointer rounded-md bg-destructive px-3 text-xs font-medium text-destructive-foreground hover:bg-destructive-hover disabled:cursor-not-allowed disabled:opacity-50"
          >
            {isDeleting ? "Deleting…" : `Delete ${sandbox.id}`}
          </button>
        </div>
      </div>
    </div>
  );
}
