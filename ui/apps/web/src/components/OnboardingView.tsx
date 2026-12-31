import { FULL_USER_NAMESPACE } from "@agent-farm/core";
import { AlertTriangle, CheckCircle2, Loader2 } from "lucide-react";
import { useState } from "react";

interface OnboardingViewProps {
  onContinue: () => void;
  onNotify: (message: string, tone?: "info" | "error") => void;
}

type OnboardingStage = "provisioning" | "ready" | "terminating";

export function OnboardingView({ onContinue, onNotify }: OnboardingViewProps) {
  const [stage, setStage] = useState<OnboardingStage>("ready");

  const steps =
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
              Authenticated via Okta as <span className="font-mono text-foreground">alex@company.com</span>. Reconciles your cluster-scoped <code>User</code> CR and isolated namespace.
            </p>
          </div>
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
        </div>

        <dl className="grid gap-2 rounded-md border border-border bg-surface-chrome p-3 text-xs sm:grid-cols-2">
          <div>
            <dt className="text-muted-foreground">Assigned Namespace</dt>
            <dd className="mt-0.5 break-all font-mono text-[13px] text-foreground">
              {FULL_USER_NAMESPACE}
            </dd>
          </div>
          <div>
            <dt className="text-muted-foreground">Default Quota</dt>
            <dd className="mt-0.5 font-mono text-[13px] text-foreground">
              5 Sandboxes (count/kennels.control-plane.agentfarm.dev)
            </dd>
          </div>
        </dl>

        {stage === "terminating" ? (
          <div
            role="alert"
            className="flex items-start gap-2 rounded-md border border-status-failed-border bg-status-failed-bg p-3 text-xs text-status-failed"
          >
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
            <div>
              <strong>NamespaceTerminating:</strong> Your namespace is terminating and waiting on finalizer cleanup for <code>legacy-etl</code>. Contact a platform admin if teardown remains stuck beyond 5 minutes.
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
                (stage === "terminating" && step.type === "Ready");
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

        <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
          <button
            type="button"
            onClick={() => {
              setStage("ready");
              onNotify("Polled User.status — Ready (Onboarded)");
            }}
            className="h-8 cursor-pointer rounded-md border border-input bg-card px-3 text-xs font-medium text-foreground hover:bg-muted"
          >
            Re-check Status
          </button>
          <button
            type="button"
            disabled={stage !== "ready"}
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
