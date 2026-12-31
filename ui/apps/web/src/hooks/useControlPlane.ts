import {
  ControlPlaneClient,
  INITIAL_SANDBOXES,
  normalizeKennelPhase,
  type Sandbox,
} from "@agent-farm/core";
import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";

const client = new ControlPlaneClient();

/**
 * Queries live /v1/sandboxes from sandbox-controlplane when available,
 * falling back cleanly to standalone demo fixtures during local Vite UI work.
 *
 * Adaptive polling per MASTER.md §6:
 *  - 3s when any sandbox is Pending/Provisioning/Deleting
 *  - 30s steady-state
 *  - paused while tab is hidden (refetchIntervalInBackground: false)
 */
export function useSandboxesQuery(localOverrides: Sandbox[]) {
  const query = useQuery({
    queryKey: ["sandboxes"],
    queryFn: async (): Promise<{ mode: "live" | "demo"; items: Sandbox[] }> => {
      try {
        const res = await client.listSandboxes();
        return { mode: "live", items: res.sandboxes };
      } catch {
        return { mode: "demo", items: INITIAL_SANDBOXES };
      }
    },
    refetchIntervalInBackground: false,
    refetchInterval: (q) => {
      const items = q.state.data?.items ?? [];
      if (q.state.data?.mode !== "live") return false;
      const hasInFlight = items.some((s) => {
        const p = normalizeKennelPhase(s.rawPhase, s.deletionTimestamp);
        return p === "provisioning" || p === "terminating";
      });
      return hasInFlight ? 3000 : 30000;
    },
  });

  const mode = query.data?.mode ?? "demo";
  const sandboxes = useMemo(() => {
    if (mode === "live" && query.data?.items) return query.data.items;
    return localOverrides;
  }, [mode, query.data, localOverrides]);

  return {
    sandboxes,
    mode,
    isLoading: query.isLoading,
    isStaleError: query.isError,
    refetch: query.refetch,
  };
}
