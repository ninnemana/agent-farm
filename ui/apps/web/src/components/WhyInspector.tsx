import {
  formatScopedHandle,
  getObservedGeneration,
  normalizeKennelPhase,
  tokenStore,
  type Sandbox,
} from "@agent-farm/core";
import { AlertTriangle, ExternalLink, X } from "lucide-react";
import { useEffect, useState } from "react";

interface WhyInspectorProps {
  sandbox: Sandbox;
  onClose: () => void;
  onRemediate: (filter: "idle" | "provisioning") => void;
  onNotify: (message: string, tone?: "info" | "error") => void;
}

export function WhyInspector({
  sandbox,
  onClose,
  onRemediate,
  onNotify,
}: WhyInspectorProps) {
  const phase = normalizeKennelPhase(sandbox.rawPhase, sandbox.deletionTimestamp);
  const scopedRef = formatScopedHandle(sandbox);
  const observedGen = getObservedGeneration(sandbox);
  const [copiedField, setCopiedField] = useState<string | null>(null);
  const [copyFailedField, setCopyFailedField] = useState<string | null>(null);
  const [mintedExpiry, setMintedExpiry] = useState<number | null>(() => {
    const existing = tokenStore.get(sandbox.namespace, sandbox.id);
    return existing ? existing.expiresAtUnix : null;
  });
  const [nowSec, setNowSec] = useState(() => Math.floor(Date.now() / 1000));

  useEffect(() => {
    const existing = tokenStore.get(sandbox.namespace, sandbox.id);
    setMintedExpiry(existing ? existing.expiresAtUnix : null);
    setCopiedField(null);
    setCopyFailedField(null);
  }, [sandbox.id, sandbox.namespace]);

  useEffect(() => {
    if (!mintedExpiry) return;
    const id = window.setInterval(() => setNowSec(Math.floor(Date.now() / 1000)), 1000);
    return () => window.clearInterval(id);
  }, [mintedExpiry]);

  const handleCopy = async (field: string, value: string) => {
    setCopyFailedField(null);
    try {
      await navigator.clipboard.writeText(value);
      setCopiedField(field);
      onNotify(`Copied ${value}`);
      window.setTimeout(() => setCopiedField(null), 1500);
    } catch {
      setCopyFailedField(field);
      onNotify(`Clipboard unavailable; select and copy ${value} manually`, "error");
    }
  };

  const handleMintToken = () => {
    const expiresAtUnix = Math.floor(Date.now() / 1000) + 900;
    tokenStore.set({
      token: `v2.k1.${sandbox.id}.ephemeral`,
      namespace: sandbox.namespace,
      sandboxId: sandbox.id,
      launchPort: 7681,
      expiresAtUnix,
      scope: "browser-session",
    });
    setMintedExpiry(expiresAtUnix);
    setNowSec(Math.floor(Date.now() / 1000));
    onNotify(`Minted in-memory browser session token for ${sandbox.id} (port=0)`);
  };

  const remaining = mintedExpiry ? Math.max(0, mintedExpiry - nowSec) : 0;

  return (
    <aside
      id="sandboxInspector"
      aria-label="Sandbox diagnostics inspector"
      className="flex w-full flex-col gap-4 border-t border-border bg-card p-4 lg:w-[360px] lg:shrink-0 lg:border-l lg:border-t-0"
    >
      <div className="flex items-start justify-between gap-2">
        <div>
          <h3 className="text-[15px] font-semibold text-foreground">
            {sandbox.id}
          </h3>
          <div className="mt-0.5 flex items-center gap-1.5 text-muted-foreground">
            <span className="font-mono text-[13px]">{scopedRef}</span>
            <button
              type="button"
              onClick={() => void handleCopy("ref", scopedRef)}
              aria-label={`Copy scoped reference ${scopedRef}`}
              className={`cursor-pointer rounded px-1.5 py-0.5 text-xs font-medium hover:bg-muted ${
                copyFailedField === "ref" ? "text-status-failed" : "text-muted-foreground"
              }`}
            >
              {copyFailedField === "ref"
                ? "Copy failed"
                : copiedField === "ref"
                  ? "Copied"
                  : "Copy"}
            </button>
          </div>
        </div>
        <button
          type="button"
          onClick={onClose}
          aria-label="Close inspector"
          className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
        >
          <X className="h-4 w-4" aria-hidden="true" />
        </button>
      </div>

      {sandbox.diagnosis ? (
        <div
          role="region"
          aria-labelledby="inspectorAlertTitle"
          className={`grid justify-items-start gap-2 rounded-md border px-3 py-2.5 text-xs ${
            sandbox.diagnosis.severity === "error"
              ? "border-status-failed-border bg-status-failed-bg text-status-failed"
              : "border-status-provisioning-border bg-status-provisioning-bg text-status-provisioning"
          }`}
        >
          <div id="inspectorAlertTitle" className="flex items-center gap-1.5 font-semibold">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span>{sandbox.diagnosis.title}</span>
          </div>
          <p className="leading-relaxed">{sandbox.diagnosis.body}</p>
          {sandbox.diagnosis.remediationLabel && sandbox.diagnosis.remediationFilter ? (
            <button
              type="button"
              onClick={() => onRemediate(sandbox.diagnosis!.remediationFilter!)}
              className="h-7 cursor-pointer rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
            >
              {sandbox.diagnosis.remediationLabel}
            </button>
          ) : null}
        </div>
      ) : null}

      <div className="grid gap-2.5 border-t border-border pt-3 text-xs">
        <div className="grid gap-0.5">
          <span className="text-muted-foreground">Namespace</span>
          <span className="break-all font-mono text-[13px] text-foreground">
            {sandbox.namespace}
          </span>
        </div>
        <div className="grid gap-0.5">
          <span className="text-muted-foreground">Request ID</span>
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-mono text-[13px] text-foreground">
              {sandbox.requestId}
            </span>
            <button
              type="button"
              onClick={() => void handleCopy("req", sandbox.requestId)}
              aria-label={`Copy request ID ${sandbox.requestId}`}
              className={`cursor-pointer rounded px-1.5 py-0.5 text-xs font-medium hover:bg-muted ${
                copyFailedField === "req" ? "text-status-failed" : "text-muted-foreground"
              }`}
            >
              {copyFailedField === "req"
                ? "Copy failed"
                : copiedField === "req"
                  ? "Copied"
                  : "Copy"}
            </button>
            <a
              href={`#otel-${sandbox.requestId}`}
              aria-label={`Open OpenTelemetry trace for ${sandbox.requestId}`}
              className="inline-flex items-center gap-1 text-xs font-medium text-link hover:underline"
            >
              <span>OTel</span>
              <ExternalLink className="h-3 w-3" aria-hidden="true" />
            </a>
          </div>
        </div>
        <div className="grid gap-0.5">
          <span className="text-muted-foreground">GatewayKey</span>
          <span className="break-all font-mono text-[13px] text-foreground">
            {sandbox.gatewayKeyRef}
          </span>
        </div>
        <div className="grid gap-0.5">
          <span className="text-muted-foreground">Resources</span>
          <span className="font-mono text-[13px] tabular-nums text-foreground">
            {sandbox.resourcesSummary}
            {typeof observedGen === "number" && observedGen < sandbox.generation
              ? ` · Reconciling gen ${sandbox.generation} (obs ${observedGen})`
              : ""}
          </span>
        </div>
      </div>

      <div className="border-t border-border pt-3">
        <h4 className="mb-2 text-xs font-semibold uppercase tracking-wider text-muted-foreground">
          Why Dependency Chain
        </h4>
        <ul className="border-t border-border">
          {sandbox.conditions.map((c) => {
            const tone =
              c.status === "True"
                ? "text-status-ready"
                : c.reason.includes("Quota") || phase === "failed"
                  ? "text-status-failed"
                  : phase === "terminating"
                    ? "text-status-terminating"
                    : "text-status-provisioning";
            return (
              <li
                key={c.type}
                className="flex items-start justify-between gap-2 border-b border-border py-2 text-xs"
              >
                <div className="min-w-0">
                  <span className="block text-sm font-medium text-foreground">
                    {c.label}
                  </span>
                  <span className="block break-words font-mono text-[13px] text-muted-foreground">
                    {c.type} · {c.reason}
                  </span>
                </div>
                <div className="flex shrink-0 flex-col items-end gap-0.5">
                  <span className={`font-mono text-[13px] ${tone}`}>{c.status}</span>
                  <span className="tabular-nums text-muted-foreground">
                    {c.lastTransitionTime}
                  </span>
                </div>
              </li>
            );
          })}
        </ul>
      </div>

      <div className="grid gap-2 border-t border-border pt-3">
        <button
          type="button"
          disabled={phase !== "ready"}
          onClick={handleMintToken}
          className="inline-flex h-8 w-full cursor-pointer items-center justify-center rounded-md border border-input bg-card px-3 text-[13px] font-medium text-foreground hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
        >
          Mint Browser Session Token
        </button>
        {mintedExpiry ? (
          <div
            className={`grid gap-1 rounded-md border px-2.5 py-2 text-xs ${
              remaining === 0
                ? "border-status-provisioning-border bg-status-provisioning-bg text-status-provisioning"
                : "border-status-ready-border bg-status-ready-bg text-status-ready"
            }`}
          >
            <strong className="font-mono text-[13px]">
              ?token=v2.k1.{sandbox.id}… (Launch Port 7681)
            </strong>
            <span className="tabular-nums">
              {remaining === 0
                ? "Expired — click Mint Browser Session Token to re-mint"
                : `Expires in ${Math.floor(remaining / 60)}:${String(remaining % 60).padStart(2, "0")} · in-memory only`}
            </span>
          </div>
        ) : null}
        <p className="text-xs text-muted-foreground">
          {phase === "ready"
            ? "In-memory only · cleared on reload · calls MintToken(port=0)"
            : "Requires Ready phase · calls MintToken(port=0) for sandbox session cookie"}
        </p>
      </div>
    </aside>
  );
}
