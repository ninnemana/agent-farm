import type { VisualPhase } from "@agent-farm/core";
import {
  AlertTriangle,
  CheckCircle2,
  Clock,
  Loader2,
  PauseCircle,
} from "lucide-react";

const PHASE_META: Record<
  VisualPhase,
  { label: string; cls: string; Icon: typeof CheckCircle2; spin?: boolean }
> = {
  ready: {
    label: "Ready",
    cls: "border-status-ready-border bg-status-ready-bg text-status-ready",
    Icon: CheckCircle2,
  },
  provisioning: {
    label: "Provisioning",
    cls: "border-status-provisioning-border bg-status-provisioning-bg text-status-provisioning",
    Icon: Loader2,
    spin: true,
  },
  suspended: {
    label: "Suspended",
    cls: "border-status-suspended-border bg-status-suspended-bg text-status-suspended",
    Icon: PauseCircle,
  },
  failed: {
    label: "Failed",
    cls: "border-status-failed-border bg-status-failed-bg text-status-failed",
    Icon: AlertTriangle,
  },
  terminating: {
    label: "Terminating",
    cls: "border-status-terminating-border bg-status-terminating-bg text-status-terminating",
    Icon: Clock,
  },
};

export function PhaseBadge({ phase }: { phase: VisualPhase }) {
  const { label, cls, Icon, spin } = PHASE_META[phase];
  return (
    <span
      className={`inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border px-2.5 py-1 text-xs font-medium ${cls}`}
    >
      <Icon
        className={`h-3.5 w-3.5 shrink-0 ${spin ? "animate-spin" : ""}`}
        aria-hidden="true"
      />
      <span>{label}</span>
    </span>
  );
}
