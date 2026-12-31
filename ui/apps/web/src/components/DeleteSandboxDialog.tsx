import type { Sandbox } from "@agent-farm/core";
import { useState } from "react";

interface DeleteSandboxDialogProps {
  sandbox: Sandbox;
  onCancel: () => void;
  onConfirm: (sandbox: Sandbox) => void;
}

export function DeleteSandboxDialog({
  sandbox,
  onCancel,
  onConfirm,
}: DeleteSandboxDialogProps) {
  const [typed, setTyped] = useState("");
  const matched = typed.trim() === sandbox.id;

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

        <ul className="list-disc space-y-1 pl-4 text-xs text-muted-foreground">
          <li>Upstream <code>Sandbox</code> pod &amp; workspace PVC (per <code>deletionPolicy</code>)</li>
          <li>Per-sandbox <code>GatewayKey</code> Secret &amp; <code>llm</code> hash ConfigMap</li>
          <li><code>{sandbox.id}-mcp</code> ExternalSecret &amp; Postgres conversations</li>
          <li className="text-status-failed">
            Control-plane delete also removes the shared backend MCP secret at{" "}
            <code className="font-mono">teams/&lt;team&gt;/users/&lt;hash&gt;/mcp</code>
          </li>
        </ul>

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
            autoFocus
            className="h-8 rounded-md border border-input bg-card px-2.5 font-mono text-[13px] text-foreground"
          />
        </div>

        <div className="flex justify-end gap-2">
          <button
            type="button"
            onClick={onCancel}
            className="h-8 cursor-pointer rounded-md border border-input bg-card px-3 text-xs font-medium text-foreground hover:bg-muted"
          >
            Cancel
          </button>
          <button
            type="button"
            disabled={!matched}
            onClick={() => onConfirm(sandbox)}
            className="h-8 cursor-pointer rounded-md bg-destructive px-3 text-xs font-medium text-destructive-foreground hover:bg-destructive-hover disabled:cursor-not-allowed disabled:opacity-50"
          >
            Delete {sandbox.id}
          </button>
        </div>
      </div>
    </div>
  );
}
