import {
  INITIAL_ACTIVITY_SUMMARY,
  requestIdSchema,
  SessionExpiredError,
  type ActivitySummaryResponse,
  type RequestLookupResponse,
} from "@agent-farm/core";
import {
  Activity,
  AlertTriangle,
  Check,
  CheckCircle2,
  Clock,
  Copy,
  ExternalLink,
  RefreshCw,
  Search,
} from "lucide-react";
import { useRef, useState } from "react";
import {
  controlPlaneClient,
  useActivitySummaryQuery,
} from "../hooks/useControlPlane.ts";

interface HealthViewProps {
  dataMode?: "live" | "demo";
  onSessionExpired?: () => void;
  onNotify: (message: string, tone?: "info" | "error") => void;
}

function formatEventTime(iso: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toISOString().slice(11, 19) + "Z";
}

function isErrorReason(reason: string): boolean {
  const r = reason.toLowerCase();
  return (
    r.includes("exceeded") ||
    r.includes("failed") ||
    r.includes("expired") ||
    r.includes("missing") ||
    r.includes("down") ||
    r.includes("invalid") ||
    r.includes("conflict")
  );
}

export function HealthView({
  dataMode = "demo",
  onSessionExpired,
  onNotify,
}: HealthViewProps) {
  const {
    summary: liveSummary,
    isLoading,
    isFetching,
    isError,
    error: liveError,
    refetch,
  } = useActivitySummaryQuery(dataMode === "live", onSessionExpired);

  const summary: ActivitySummaryResponse =
    dataMode === "live"
      ? (liveSummary ?? {
          scope: "namespace",
          quota: { used: 0, active: 0, terminating: 0, limit: 5 },
          stuckDependencies: [
            { dependency: "CredentialsSynced", count: 0 },
            { dependency: "GatewayKeyReady", count: 0 },
            { dependency: "PresetsReady", count: 0 },
          ],
          events: [],
          generatedAt: "",
        })
      : INITIAL_ACTIVITY_SUMMARY;

  const [requestIdInput, setRequestIdInput] = useState("");
  const [lookupError, setLookupError] = useState<string | null>(null);
  const [lookupLoading, setLookupLoading] = useState(false);
  const [lookupResult, setLookupResult] = useState<RequestLookupResponse | null>(null);
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const lookupErrorRef = useRef<HTMLDivElement | null>(null);

  const totalStuck = summary.stuckDependencies.reduce((acc, d) => acc + d.count, 0);
  const liveLoadError =
    dataMode === "live" && isError && !(liveError instanceof SessionExpiredError)
      ? liveError
      : null;

  const runLookup = async (rawId: string) => {
    const trimmed = rawId.trim();
    const parsed = requestIdSchema.safeParse(trimmed);
    if (!parsed.success) {
      setLookupError(parsed.error.issues[0]?.message ?? "Invalid requestID format.");
      setLookupResult(null);
      window.setTimeout(() => lookupErrorRef.current?.focus(), 0);
      return;
    }

    setLookupError(null);
    if (dataMode === "live") {
      setLookupLoading(true);
      try {
        const res = await controlPlaneClient.lookupRequestID(trimmed);
        setLookupResult(res);
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          onSessionExpired?.();
        } else {
          setLookupError(
            err instanceof Error ? err.message : "Request correlation lookup failed."
          );
          window.setTimeout(() => lookupErrorRef.current?.focus(), 0);
        }
      } finally {
        setLookupLoading(false);
      }
      return;
    }

    const matched = INITIAL_ACTIVITY_SUMMARY.events.filter(
      (ev) => ev.requestID === trimmed
    );
    setLookupResult({
      requestID: trimmed,
      otelTraceURL: `https://otel.agentfarm.local/trace?requestId=${encodeURIComponent(trimmed)}`,
      events: matched,
    });
  };

  const handleLookupSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    void runLookup(requestIdInput);
  };

  const handleCopyRequestID = async (id: string) => {
    try {
      await navigator.clipboard.writeText(id);
      setCopiedId(id);
      onNotify(`Copied requestID ${id}`);
      window.setTimeout(() => setCopiedId((prev) => (prev === id ? null : prev)), 1500);
    } catch {
      onNotify("Clipboard unavailable; select and copy the requestID manually", "error");
    }
  };

  return (
    <section
      aria-label="Activity and Health"
      className="flex flex-1 flex-col gap-5 bg-card p-4 lg:p-6"
    >
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border pb-4">
        <div>
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-xl font-semibold tracking-tight text-foreground">
              Activity &amp; Health
            </h1>
            <span className="inline-flex h-6 items-center rounded-full border border-border bg-muted px-2.5 font-mono text-xs text-muted-foreground">
              Scope: {summary.scope}
            </span>
          </div>
          <p className="mt-0.5 text-xs text-muted-foreground">
            Real control-plane reconciliation telemetry, dependency readiness, quota slots, and <code>requestID</code> trace correlation.
          </p>
        </div>

        <div className="flex items-center gap-2">
          {liveLoadError ? (
            <span className="inline-flex h-7 items-center gap-1.5 rounded-full border border-status-failed-border bg-status-failed-bg px-2.5 text-xs font-medium text-status-failed">
              <AlertTriangle className="h-3.5 w-3.5" aria-hidden="true" />
              Stale data
            </span>
          ) : (
            <span className="inline-flex h-7 items-center gap-1.5 rounded-full border border-status-ready-border bg-status-ready-bg px-2.5 text-xs font-medium tabular-nums text-status-ready">
              <CheckCircle2 className="h-3.5 w-3.5" aria-hidden="true" />
              {dataMode === "live"
                ? isFetching
                  ? "Refreshing…"
                  : "Live polling"
                : "Demo readout"}
            </span>
          )}
          <button
            type="button"
            onClick={() => void refetch()}
            disabled={dataMode !== "live"}
            className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
          >
            <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
            <span>Refresh</span>
          </button>
        </div>
      </div>

      {liveLoadError ? (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-status-failed-border bg-status-failed-bg px-3 py-2.5 text-xs text-status-failed"
        >
          <span className="inline-flex items-center gap-1.5 font-medium">
            <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
            <span>
              {liveLoadError instanceof Error
                ? liveLoadError.message
                : "Unable to load activity summary."}
            </span>
          </span>
          <button
            type="button"
            onClick={() => void refetch()}
            className="h-7 cursor-pointer rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
          >
            Retry
          </button>
        </div>
      ) : null}

      {/* Compact Semantic Summary Strip */}
      <div className="grid gap-3 md:grid-cols-3">
        <div className="flex flex-col gap-2 rounded-md border border-border bg-surface-chrome p-3.5">
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs font-medium text-muted-foreground">
              Stuck Dependencies
            </span>
            {totalStuck > 0 ? (
              <span className="inline-flex items-center gap-1 rounded-full border border-status-provisioning-border bg-status-provisioning-bg px-2 py-0.5 text-xs font-medium tabular-nums text-status-provisioning">
                <AlertTriangle className="h-3.5 w-3.5" aria-hidden="true" />
                {totalStuck} stuck
              </span>
            ) : (
              <span className="inline-flex items-center gap-1 rounded-full border border-status-ready-border bg-status-ready-bg px-2 py-0.5 text-xs font-medium tabular-nums text-status-ready">
                <CheckCircle2 className="h-3.5 w-3.5" aria-hidden="true" />
                All healthy
              </span>
            )}
          </div>
          <dl className="grid gap-1 text-xs">
            {summary.stuckDependencies.map((dep) => (
              <div key={dep.dependency} className="flex items-center justify-between gap-2">
                <dt className="font-mono text-[13px] text-foreground">{dep.dependency}</dt>
                <dd
                  className={`font-mono font-semibold tabular-nums ${
                    dep.count > 0 ? "text-status-failed" : "text-muted-foreground"
                  }`}
                >
                  {dep.count}
                </dd>
              </div>
            ))}
          </dl>
        </div>

        <div className="flex flex-col gap-2 rounded-md border border-border bg-surface-chrome p-3.5">
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs font-medium text-muted-foreground">
              Namespace Quota
            </span>
            <span className="font-mono text-sm font-semibold tabular-nums text-foreground">
              {summary.quota.used} / {summary.quota.limit || "∞"}
            </span>
          </div>
          <dl className="grid gap-1 text-xs">
            <div className="flex justify-between gap-2">
              <dt className="text-muted-foreground">Active sandboxes</dt>
              <dd className="font-mono tabular-nums text-foreground">{summary.quota.active}</dd>
            </div>
            <div className="flex justify-between gap-2">
              <dt className="text-muted-foreground">Terminating (holds slot ≤5m)</dt>
              <dd className="font-mono tabular-nums text-foreground">
                {summary.quota.terminating}
              </dd>
            </div>
          </dl>
        </div>

        <div className="flex flex-col gap-2 rounded-md border border-border bg-surface-chrome p-3.5">
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs font-medium text-muted-foreground">
              Telemetry Status
            </span>
            <Activity className="h-4 w-4 text-muted-foreground" aria-hidden="true" />
          </div>
          <dl className="grid gap-1 text-xs">
            <div className="flex justify-between gap-2">
              <dt className="text-muted-foreground">Recent events</dt>
              <dd className="font-mono tabular-nums text-foreground">
                {summary.events.length}
              </dd>
            </div>
            <div className="flex justify-between gap-2">
              <dt className="text-muted-foreground">Last updated</dt>
              <dd className="font-mono tabular-nums text-foreground">
                {formatEventTime(summary.generatedAt)}
              </dd>
            </div>
          </dl>
        </div>
      </div>

      {/* requestID Lookup Bar */}
      <div className="grid gap-3 rounded-md border border-border bg-surface-chrome p-4">
        <div>
          <h2 className="text-[15px] font-semibold text-foreground">
            Correlate by requestID
          </h2>
          <p className="text-xs text-muted-foreground">
            Matches <code>^[A-Za-z0-9._:-]+$</code> (≤128 chars) against recent condition transitions, Kubernetes Events, and external OpenTelemetry traces.
          </p>
        </div>

        <form onSubmit={handleLookupSubmit} noValidate className="flex flex-wrap items-center gap-2">
          <label htmlFor="health-request-id-input" className="sr-only">
            Request ID
          </label>
          <input
            id="health-request-id-input"
            type="text"
            value={requestIdInput}
            onChange={(e) => setRequestIdInput(e.target.value)}
            placeholder="req_7f3c9a1e2b4d6f80"
            className="min-h-11 flex-1 min-w-[220px] rounded-md border border-input bg-card px-2.5 font-mono text-[13px] text-foreground lg:min-h-0 lg:h-8"
          />
          <button
            type="submit"
            disabled={lookupLoading}
            className="inline-flex min-h-11 cursor-pointer items-center gap-1.5 rounded-md bg-primary px-3 text-xs font-medium text-primary-foreground hover:bg-primary-hover disabled:cursor-not-allowed disabled:opacity-60 lg:min-h-0 lg:h-8"
          >
            <Search className="h-3.5 w-3.5" aria-hidden="true" />
            <span>{lookupLoading ? "Looking up…" : "Lookup"}</span>
          </button>
          {lookupResult ? (
            <button
              type="button"
              onClick={() => {
                setLookupResult(null);
                setRequestIdInput("");
                setLookupError(null);
              }}
              className="inline-flex min-h-11 cursor-pointer items-center rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted lg:min-h-0 lg:h-8"
            >
              Clear
            </button>
          ) : null}
        </form>

        {lookupError ? (
          <div
            ref={lookupErrorRef}
            role="alert"
            tabIndex={-1}
            className="rounded-md border border-status-failed-border bg-status-failed-bg px-3 py-2 text-xs text-status-failed focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
          >
            {lookupError}
          </div>
        ) : null}

        {lookupResult ? (
          <div className="grid gap-2.5 rounded-md border border-border bg-card p-3 text-xs">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-2">
                <span className="font-semibold text-foreground">Trace Correlation:</span>
                <code className="font-mono text-[13px] text-foreground">
                  {lookupResult.requestID}
                </code>
                <span className="font-mono tabular-nums text-muted-foreground">
                  ({lookupResult.events.length} matching{" "}
                  {lookupResult.events.length === 1 ? "event" : "events"})
                </span>
              </div>
              {lookupResult.otelTraceURL ? (
                <a
                  href={lookupResult.otelTraceURL}
                  target="_blank"
                  rel="noopener noreferrer"
                  aria-label={`Open OpenTelemetry trace for ${lookupResult.requestID} in new tab`}
                  className="inline-flex items-center gap-1 font-medium text-link hover:underline"
                >
                  <span>Open in OTel Trace Viewer</span>
                  <ExternalLink className="h-3.5 w-3.5" aria-hidden="true" />
                </a>
              ) : (
                <span className="text-muted-foreground">
                  Configure <code>--otel-trace-url-template</code> for external trace links.
                </span>
              )}
            </div>
            {lookupResult.events.length === 0 ? (
              <p className="text-muted-foreground">
                No matching control-plane condition transitions or Kubernetes Events found in your visible scope.
              </p>
            ) : (
              <ul className="divide-y divide-border">
                {lookupResult.events.map((ev, idx) => (
                  <li key={`${ev.timestamp}-${ev.sandboxName}-${idx}`} className="py-2">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="font-mono text-[13px] font-medium text-foreground">
                        {ev.namespace}/{ev.sandboxName || "—"} · {ev.reason}
                      </span>
                      <span className="font-mono tabular-nums text-muted-foreground">
                        {formatEventTime(ev.timestamp)}
                      </span>
                    </div>
                    <p className="mt-0.5 text-muted-foreground">{ev.message}</p>
                  </li>
                ))}
              </ul>
            )}
          </div>
        ) : null}
      </div>

      {/* Recent Reconcile & Router Events */}
      <div className="grid gap-3">
        <h2 className="text-[15px] font-semibold text-foreground">
          Recent Reconcile &amp; Router Events
        </h2>

        {/* Mobile Labeled Cards (< 1024px) */}
        <div className="grid gap-3 lg:hidden">
          {summary.events.length === 0 ? (
            <div className="rounded-md border border-dashed border-border-strong p-6 text-center text-xs text-muted-foreground">
              No recent reconcile or Kubernetes Events recorded in this scope.
            </div>
          ) : (
            summary.events.map((ev, idx) => {
              const failed = isErrorReason(ev.reason);
              return (
                <article
                  key={`ev-card-${idx}`}
                  className="grid gap-2 rounded-md border border-border bg-card p-3.5 text-xs"
                >
                  <div className="flex items-start justify-between gap-2">
                    <span className="font-mono text-[13px] font-semibold text-foreground">
                      {ev.sandboxName || "namespace"}
                    </span>
                    <span
                      className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-xs font-medium ${
                        failed
                          ? "border-status-failed-border bg-status-failed-bg text-status-failed"
                          : "border-status-ready-border bg-status-ready-bg text-status-ready"
                      }`}
                    >
                      {failed ? (
                        <AlertTriangle className="h-3.5 w-3.5" aria-hidden="true" />
                      ) : (
                        <Clock className="h-3.5 w-3.5" aria-hidden="true" />
                      )}
                      {ev.reason}
                    </span>
                  </div>
                  <p className="text-muted-foreground">{ev.message}</p>
                  <div className="flex flex-wrap items-center justify-between gap-2 text-muted-foreground">
                    <span className="font-mono tabular-nums">
                      {formatEventTime(ev.timestamp)}
                    </span>
                    {ev.requestID ? (
                      <button
                        type="button"
                        onClick={() => void handleCopyRequestID(ev.requestID!)}
                        className="inline-flex min-h-8 cursor-pointer items-center gap-1 font-mono text-link hover:underline"
                      >
                        <Copy className="h-3 w-3" aria-hidden="true" />
                        <span>{ev.requestID}</span>
                      </button>
                    ) : null}
                  </div>
                </article>
              );
            })
          )}
        </div>

        {/* Desktop Table (>= 1024px) */}
        <div className="hidden overflow-x-auto rounded-md border border-border lg:block">
          <table className="w-full border-collapse text-left">
            <caption className="sr-only">
              Recent reconcile and router events with timestamp, sandbox, cause, redacted message, and requestID
            </caption>
            <thead>
              <tr className="border-b border-border bg-muted text-xs font-medium text-muted-foreground">
                <th scope="col" className="px-3 py-2">Timestamp</th>
                <th scope="col" className="px-3 py-2">Sandbox</th>
                <th scope="col" className="px-3 py-2">Event / Cause</th>
                <th scope="col" className="px-3 py-2">Redacted Message</th>
                <th scope="col" className="px-3 py-2">requestID</th>
              </tr>
            </thead>
            <tbody>
              {isLoading ? (
                [0, 1, 2].map((i) => (
                  <tr key={`skel-${i}`} className="h-14 border-t border-border first:border-t-0" aria-busy="true">
                    <td colSpan={5} className="px-3 py-3">
                      <div className="grid grid-cols-4 gap-3" role="status">
                        <span className="sr-only">Loading events</span>
                        <div className="h-3 rounded bg-muted" aria-hidden="true" />
                        <div className="h-3 rounded bg-muted" aria-hidden="true" />
                        <div className="h-3 rounded bg-muted" aria-hidden="true" />
                        <div className="h-3 rounded bg-muted" aria-hidden="true" />
                      </div>
                    </td>
                  </tr>
                ))
              ) : summary.events.length === 0 ? (
                <tr>
                  <td colSpan={5} className="p-8 text-center text-xs text-muted-foreground">
                    No recent reconcile or router events recorded in this scope.
                  </td>
                </tr>
              ) : (
                summary.events.map((ev, idx) => {
                  const failed = isErrorReason(ev.reason);
                  return (
                    <tr
                      key={`${ev.timestamp}-${ev.sandboxName}-${idx}`}
                      className="h-14 border-t border-border first:border-t-0 hover:bg-muted"
                    >
                      <td className="whitespace-nowrap px-3 py-2 font-mono text-xs tabular-nums text-muted-foreground">
                        {formatEventTime(ev.timestamp)}
                      </td>
                      <th scope="row" className="whitespace-nowrap px-3 py-2 font-normal">
                        <div className="flex flex-col">
                          <span className="font-mono text-[13px] font-medium text-foreground">
                            {ev.sandboxName || "—"}
                          </span>
                          <span className="max-w-[160px] truncate font-mono text-xs text-muted-foreground">
                            {ev.namespace}
                          </span>
                        </div>
                      </th>
                      <td className="whitespace-nowrap px-3 py-2">
                        <span
                          className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-xs font-medium ${
                            failed
                              ? "border-status-failed-border bg-status-failed-bg text-status-failed"
                              : "border-status-ready-border bg-status-ready-bg text-status-ready"
                          }`}
                        >
                          {failed ? (
                            <AlertTriangle className="h-3.5 w-3.5" aria-hidden="true" />
                          ) : (
                            <CheckCircle2 className="h-3.5 w-3.5" aria-hidden="true" />
                          )}
                          <span>{ev.reason}</span>
                        </span>
                      </td>
                      <td className="max-w-md px-3 py-2 text-xs text-foreground">
                        <p className="line-clamp-2">{ev.message}</p>
                      </td>
                      <td className="whitespace-nowrap px-3 py-2">
                        {ev.requestID ? (
                          <div className="inline-flex items-center gap-1 font-mono text-[13px]">
                            <button
                              type="button"
                              onClick={() => {
                                setRequestIdInput(ev.requestID!);
                                void runLookup(ev.requestID!);
                              }}
                              className="cursor-pointer text-link hover:underline"
                            >
                              {ev.requestID}
                            </button>
                            <button
                              type="button"
                              onClick={() => void handleCopyRequestID(ev.requestID!)}
                              aria-label={`Copy requestID ${ev.requestID}`}
                              className="inline-flex h-6 w-6 cursor-pointer items-center justify-center rounded text-muted-foreground hover:bg-surface-chrome hover:text-foreground"
                            >
                              {copiedId === ev.requestID ? (
                                <Check className="h-3.5 w-3.5 text-status-ready" aria-hidden="true" />
                              ) : (
                                <Copy className="h-3.5 w-3.5" aria-hidden="true" />
                              )}
                            </button>
                          </div>
                        ) : (
                          <span className="font-mono text-xs text-muted-foreground">—</span>
                        )}
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </div>
    </section>
  );
}
