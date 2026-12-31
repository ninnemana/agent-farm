export type RawKennelPhase =
  | "Pending"
  | "Provisioning"
  | "Ready"
  | "Suspended"
  | "Failed"
  | "Deleting";

export type VisualPhase =
  | "ready"
  | "provisioning"
  | "suspended"
  | "failed"
  | "terminating";

export type ConditionStatus = "True" | "False" | "Unknown";

export interface KennelCondition {
  type: string;
  label: string;
  status: ConditionStatus;
  reason: string;
  message?: string;
  lastTransitionTime: string;
  observedGeneration?: number;
}

export interface Sandbox {
  id: string;
  displayName?: string;
  ownerHandle: string;
  namespace: string;
  profile: string;
  rawPhase: RawKennelPhase;
  deletionTimestamp?: string;
  repoDisplay: string;
  expiresIn: string;
  expiresUrgent?: boolean;
  requestId: string;
  gatewayKeyRef: string;
  resourcesSummary: string;
  generation: number;
  observedGeneration?: number;
  diagnosis?: {
    title: string;
    body: string;
    severity: "error" | "info";
    remediationLabel?: string;
    remediationFilter?: "idle" | "provisioning";
  };
  conditions: KennelCondition[];
}

export function normalizeKennelPhase(
  rawPhase: RawKennelPhase,
  deletionTimestamp?: string
): VisualPhase {
  if (deletionTimestamp || rawPhase === "Deleting") return "terminating";
  switch (rawPhase) {
    case "Ready":
      return "ready";
    case "Pending":
    case "Provisioning":
      return "provisioning";
    case "Suspended":
      return "suspended";
    case "Failed":
      return "failed";
  }
}

export function getObservedGeneration(sandbox: Sandbox): number | undefined {
  if (typeof sandbox.observedGeneration === "number") {
    return sandbox.observedGeneration;
  }
  const ready = sandbox.conditions.find((c) => c.type === "Ready");
  return ready?.observedGeneration;
}

export function formatScopedHandle(sandbox: Pick<Sandbox, "ownerHandle" | "id">): string {
  return `${sandbox.ownerHandle}/${sandbox.id}`;
}
