import {
  FULL_USER_NAMESPACE,
  SessionExpiredError,
  type BackendConditionSummary,
} from "@agent-farm/core";
import { AlertTriangle, CheckCircle2, Loader2 } from "lucide-react";
import { useState } from "react";
import { controlPlaneClient, useUserMeQuery } from "../hooks/useControlPlane.ts";

interface OnboardingViewProps {
  dataMode?: "live" | "demo";
  onSessionExpired?: () => void;
  onContinue: () => void;
  onNotify: (message: string, tone?: "info" | "error") => void;
}

type OnboardingStage = "provisioning" | "ready" | "terminating";

interface RenderedStep {
  type: string;
  label: string;
  status: string;
  reason: string;
}

function buildLiveSteps(conditions: BackendConditionSummary[]): {
  steps: RenderedStep[];
  isReady: boolean;
  isTerminating: boolean;
  terminatingMessage: string | null;
} {
  const byType = new Map<string, BackendConditionSummary>();
  for (const c of conditions) {
    byType.set(c.type, c);
  }

  const nsReady = byType.get("NamespaceReady");
  const nsTerm = byType.get("NamespaceTerminating");
  const ready = byType.get("Ready");

  const isTerminating =
    nsTerm?.status === "True" || ready?.reason === "NamespaceTerminating";
  const isReady = ready?.status === "True" && !isTerminating;
  const terminatingMessage = isTerminating
    ? nsTerm?.message ||
      ready?.message ||
      "Your namespace is terminating and waiting on finalizer cleanup. Contact a platform admin if teardown remains stuck beyond 5 minutes."
    : null;

  const steps: RenderedStep[] = [
    nsReady
      ? {
          type: "NamespaceReady",
          label: nsReady.message || "User namespace, ResourceQuota, LimitRange & NetworkPolicy",
          status: nsReady.status,
          reason: nsReady.reason,
        }
      : {
          type: "NamespaceReady",
          label: isReady
            ? "User namespace, ResourceQuota, LimitRange & NetworkPolicy ready"
            : "Creating isolated user namespace & ResourceQuota",
          status: isReady ? "True" : "Unknown",
          reason: isReady ? "Reconciled" : "Reconciling (polling every 3s)",
        },
    nsTerm
      ? {
          type: "NamespaceTerminating",
          label:
            nsTerm.message ||
            (nsTerm.status === "True"
              ? "Namespace deletion in progress"
              : "No active teardown"),
          status: nsTerm.status,
          reason: nsTerm.reason,
        }
      : {
          type: "NamespaceTerminating",
          label: isTerminating
            ? ready?.message || "Namespace deletion in progress"
            : "No active teardown",
          status: isTerminating ? "True" : "False",
          reason: isTerminating ? ready?.reason || "NamespaceTerminating" : "Active",
        },
    ready
      ? {
          type: "Ready",
          label:
            ready.message ||
            (ready.status === "True"
              ? "User onboarded and ready to launch sandboxes"
              : "Waiting for controller reconciliation"),
          status: ready.status,
          reason: ready.reason,
        }
      : {
          type: "Ready",
          label: "Waiting for RoleBindings, LimitRange, and NetworkPolicy",
          status: "Unknown",
          reason: "Pending",
        },
  ];

  // Surface any additional live User.status.conditions (e.g. SecretStoreReady, CiliumPolicyConfigured).
  for (const c of conditions) {
    if (
      c.type === "NamespaceReady" ||
      c.type === "NamespaceTerminating" ||
      c.type === "Ready"
    ) {
      continue;
    }
    steps.push({
      type: c.type,
      label: c.message || c.type,
      status: c.status,
      reason: c.reason,
    });
  }

  return { steps, isReady, isTerminating, terminatingMessage };
}

export function OnboardingView({
  dataMode = "demo",
  onSessionExpired,
  onContinue,
  onNotify,
}: OnboardingViewProps) {
  const isLive = dataMode === "live";
  const [stage, setStage] = useState<OnboardingStage>("ready");
  const [isOnboarding, setIsOnboarding] = useState(false);
  const [onboardError, setOnboardError] = useState<string | null>(null);

  const {
    onboarded,
    user,
    isLoading,
    isFetching,
    isError,
    error,
    refetch,
  } = useUserMeQuery(isLive, onSessionExpired);

  const handleOnboardWorkspace = async () => {
    if (isOnboarding) return;
    setIsOnboarding(true);
    setOnboardError(null);
    try {
      const res = await controlPlaneClient.onboardUser();
      onNotify(`Workspace onboarding started for ${res.namespace}`);
      await refetch();
    } catch (err) {
      if (err instanceof SessionExpiredError) {
        onSessionExpired?.();
      } else {
        const msg =
          err instanceof Error ? err.message : "Failed to onboard workspace.";
        setOnboardError(msg);
        onNotify(msg, "error");
      }
    } finally {
      setIsOnboarding(false);
    }
  };

  const handleRecheck = async () => {
    if (isLive) {
      const res = await refetch();
      if (res.error instanceof SessionExpiredError) {
        onSessionExpired?.();
        return;
      }
      if (res.error) {
        onNotify(
          res.error instanceof Error ? res.error.message : "Failed to check onboarding status",
          "error"
        );
        return;
      }
      if (!res.data?.onboarded) {
        onNotify("Workspace is not onboarded yet");
      } else {
        const readyCond = res.data.user?.conditions?.find((c) => c.type === "Ready");
        onNotify(
          readyCond?.status === "True"
            ? "Polled User.status — Ready"
            : `Polled User.status — ${readyCond?.reason || "Reconciling"}`
        );
      }
      return;
    }

    setStage("ready");
    onNotify("Polled User.status — Ready (Onboarded)");
  };

  const demoSteps: RenderedStep[] =
    stage === "terminating"
      ? [
          {
            type: "NamespaceReady",
            label: "User namespace created",
            status: "True",
            reason: "Created",
          },
          {
            type: "NamespaceTerminating",
            label: "Namespace deletion in progress (blocked by finalizer)",
            status: "True",
            reason: "BlockingKennels: legacy-etl",
          },
          {
            type: "Ready",
            label: "Onboarding blocked during namespace teardown",
            status: "False",
            reason: "NamespaceTerminating",
          },
        ]
      : stage === "provisioning"
        ? [
            {
              type: "NamespaceReady",
              label: "Creating isolated user namespace & ResourceQuota",
              status: "Unknown",
              reason: "Reconciling (polling every 3s)",
            },
            {
              type: "NamespaceTerminating",
              label: "No active teardown",
              status: "False",
              reason: "Active",
            },
            {
              type: "Ready",
              label: "Waiting for RoleBindings, LimitRange, and NetworkPolicy",
              status: "False",
              reason: "Pending",
            },
          ]
        : [
            {
              type: "NamespaceReady",
              label: "User namespace, ResourceQuota, LimitRange & NetworkPolicy ready",
              status: "True",
              reason: "Created",
            },
            {
              type: "NamespaceTerminating",
              label: "No active teardown",
              status: "False",
              reason: "Active",
            },
            {
              type: "Ready",
              label: "User onboarded and ready to launch sandboxes",
              status: "True",
              reason: "Onboarded",
            },
          ];

  const liveSummary = isLive && onboarded && user ? buildLiveSteps(user.conditions ?? []) : null;
  const steps = isLive ? (liveSummary?.steps ?? []) : demoSteps;
  const isTerminating = isLive ? Boolean(liveSummary?.isTerminating) : stage === "terminating";
  const canContinue = isLive ? Boolean(liveSummary?.isReady) : stage === "ready";
  const liveAuthError = isLive && error instanceof SessionExpiredError ? error : null;
  const liveNonAuthError =
    isLive && isError && !(error instanceof SessionExpiredError) ? error : null;

  const displayedEmail = isLive
    ? user?.email || user?.subject || "your authenticated Okta account"
    : "alex@company.com";
  const displayedNamespace = isLive ? (user?.namespace ?? "Not assigned yet") : FULL_USER_NAMESPACE;

  return (
    <section
      aria-label="Okta User Onboarding"
      className="flex flex-1 flex-col items-center justify-start bg-card p-4 lg:p-8"
    >
      <div className="grid w-full max-w-2xl gap-5 rounded-lg border border-border bg-card p-5">
        <div className="flex flex-wrap items-start justify-between gap-3 border-b border-border pb-4">
          <div>
            <h1 className="text-xl font-semibold tracking-tight text-foreground">
              Workspace Onboarding
            </h1>
            <p className="mt-1 text-xs text-muted-foreground">
              Authenticated via Okta as{" "}
              <span className="font-mono text-foreground">{displayedEmail}</span>. Reconciles your cluster-scoped <code>User</code> CR and isolated namespace.
            </p>
          </div>
          {!isLive ? (
            <div className="flex items-center gap-1" role="group" aria-label="Preview onboarding states">
              {(["provisioning", "ready", "terminating"] as const).map((s) => (
                <button
                  key={s}
                  type="button"
                  aria-pressed={stage === s}
                  onClick={() => setStage(s)}
                  className={`h-7 cursor-pointer rounded-md border px-2 text-xs font-medium capitalize ${
                    stage === s
                      ? "border-primary bg-primary text-primary-foreground"
                      : "border-input bg-card text-muted-foreground hover:bg-muted"
                  }`}
                >
                  {s}
                </button>
              ))}
            </div>
          ) : null}
        </div>

        {isLive && isLoading ? (
          <div className="flex items-center gap-2 rounded-md border border-border bg-surface-chrome p-4 text-xs text-muted-foreground" role="status">
            <Loader2 className="h-4 w-4 animate-spin text-status-provisioning" aria-hidden="true" />
            <span>Checking workspace onboarding status…</span>
          </div>
        ) : liveAuthError ? (
          <div
            role="alert"
            className="flex items-start gap-2 rounded-md border border-status-failed-border bg-status-failed-bg p-3 text-xs text-status-failed"
          >
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
            <div>
              <strong>Session expired:</strong> Sign in again and select Retry to check your workspace onboarding status.
            </div>
          </div>
        ) : liveNonAuthError ? (
          <div
            role="alert"
            className="flex items-start gap-2 rounded-md border border-status-failed-border bg-status-failed-bg p-3 text-xs text-status-failed"
          >
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
            <div>
              <strong>Unable to load onboarding status:</strong>{" "}
              {liveNonAuthError instanceof Error
                ? liveNonAuthError.message
                : "Control plane request failed."}
            </div>
          </div>
        ) : isLive && !onboarded ? (
          <div className="grid gap-3 rounded-md border border-status-provisioning-border bg-status-provisioning-bg p-4 text-xs">
            <div className="flex items-start gap-2 text-status-provisioning">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
              <div>
                <h2 className="text-sm font-semibold text-foreground">Not Onboarded</h2>
                <p className="mt-1 leading-relaxed text-muted-foreground">
                  No cluster-scoped <code>User</code> resource exists for your account yet. Start workspace onboarding to provision your isolated namespace, ResourceQuota, LimitRange, and NetworkPolicy.
                </p>
              </div>
            </div>
            {onboardError ? (
              <div
                role="alert"
                className="rounded-md border border-status-failed-border bg-status-failed-bg px-3 py-2 text-xs text-status-failed"
              >
                {onboardError}
              </div>
            ) : null}
            <div>
              <button
                type="button"
                disabled={isOnboarding}
                onClick={() => void handleOnboardWorkspace()}
                className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-md bg-primary px-3 text-[13px] font-medium text-primary-foreground hover:bg-primary-hover disabled:cursor-not-allowed disabled:opacity-50"
              >
                {isOnboarding ? (
                  <>
                    <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                    <span>Onboarding…</span>
                  </>
                ) : (
                  <span>Onboard Workspace</span>
                )}
              </button>
            </div>
          </div>
        ) : (
          <>
            <dl className="grid gap-2 rounded-md border border-border bg-surface-chrome p-3 text-xs sm:grid-cols-2">
              <div>
                <dt className="text-muted-foreground">Assigned Namespace</dt>
                <dd className="mt-0.5 break-all font-mono text-[13px] text-foreground">
                  {displayedNamespace}
                </dd>
              </div>
              <div>
                <dt className="text-muted-foreground">Default Quota</dt>
                <dd className="mt-0.5 font-mono text-[13px] text-foreground">
                  5 Sandboxes (count/kennels.control-plane.agentfarm.dev)
                </dd>
              </div>
            </dl>

            {isTerminating ? (
              <div
                role="alert"
                className="flex items-start gap-2 rounded-md border border-status-failed-border bg-status-failed-bg p-3 text-xs text-status-failed"
              >
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
                <div>
                  <strong>NamespaceTerminating:</strong>{" "}
                  {isLive
                    ? liveSummary?.terminatingMessage
                    : (
                        <>
                          Your namespace is terminating and waiting on finalizer cleanup for{" "}
                          <code>legacy-etl</code>. Contact a platform admin if teardown remains stuck beyond 5 minutes.
                        </>
                      )}
                </div>
              </div>
            ) : null}

            <div>
              <h2 className="mb-2 text-xs font-semibold uppercase tracking-wider text-muted-foreground">
                User CR Conditions
              </h2>
              <ul className="border-t border-border">
                {steps.map((step) => {
                  const isOk =
                    (step.type === "NamespaceTerminating" && step.status === "False") ||
                    (step.type !== "NamespaceTerminating" && step.status === "True");
                  const isErr =
                    (step.type === "NamespaceTerminating" && step.status === "True") ||
                    (isTerminating && step.type === "Ready");
                  return (
                    <li
                      key={step.type}
                      className="flex items-start justify-between gap-3 border-b border-border py-2.5 text-xs"
                    >
                      <div className="flex items-start gap-2">
                        {isErr ? (
                          <AlertTriangle
                            className="mt-0.5 h-4 w-4 shrink-0 text-status-failed"
                            aria-hidden="true"
                          />
                        ) : isOk ? (
                          <CheckCircle2
                            className="mt-0.5 h-4 w-4 shrink-0 text-status-ready"
                            aria-hidden="true"
                          />
                        ) : (
                          <Loader2
                            className="mt-0.5 h-4 w-4 shrink-0 animate-spin text-status-provisioning"
                            aria-hidden="true"
                          />
                        )}
                        <div>
                          <span className="block text-sm font-medium text-foreground">
                            {step.label}
                          </span>
                          <span className="block font-mono text-[13px] text-muted-foreground">
                            {step.type} · {step.reason}
                          </span>
                        </div>
                      </div>
                      <span
                        className={`shrink-0 font-mono text-[13px] ${
                          isErr
                            ? "text-status-failed"
                            : isOk
                              ? "text-status-ready"
                              : "text-status-provisioning"
                        }`}
                      >
                        {step.status}
                      </span>
                    </li>
                  );
                })}
              </ul>
            </div>
          </>
        )}

        <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
          <button
            type="button"
            disabled={isLive && isFetching}
            onClick={() => void handleRecheck()}
            className="h-8 cursor-pointer rounded-md border border-input bg-card px-3 text-xs font-medium text-foreground hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
          >
            {isLive && isFetching ? "Checking…" : "Re-check Status"}
          </button>
          <button
            type="button"
            disabled={!canContinue}
            onClick={onContinue}
            className="h-8 cursor-pointer rounded-md bg-primary px-3 text-[13px] font-medium text-primary-foreground hover:bg-primary-hover disabled:cursor-not-allowed disabled:opacity-50"
          >
            Continue to Sandboxes
          </button>
        </div>
      </div>
    </section>
  );
}
