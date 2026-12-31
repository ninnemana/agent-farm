import {
  ControlPlaneClient,
  DEFAULT_PROFILES,
  INITIAL_API_KEYS,
  INITIAL_SANDBOXES,
  isOfflineFallbackError,
  normalizeKennelPhase,
  SessionExpiredError,
  type ApiKeySummary,
  type ProfileSummary,
  type Sandbox,
} from "@agent-farm/core";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useState } from "react";

export const controlPlaneClient = new ControlPlaneClient();

/**
 * Queries live /v1/sandboxes from sandbox-controlplane when available,
 * falling back cleanly to standalone demo fixtures ONLY on network/unreachable
 * errors (or non-JSON dev-server responses).
 *
 * 401 SessionExpiredError is NEVER swallowed into demo mode: it exposes
 * sessionExpired=true so App.tsx displays the persistent Session Expired banner
 * without clearing unsaved form state.
 *
 * Adaptive polling per MASTER.md §6:
 *  - 3s when any sandbox is Pending/Provisioning/Deleting
 *  - 30s steady-state
 *  - paused while tab is hidden (refetchIntervalInBackground: false)
 */
export function useSandboxesQuery(localOverrides: Sandbox[]) {
  const [sessionExpired, setSessionExpired] = useState(false);

  const query = useQuery({
    queryKey: ["sandboxes"],
    retry: (_count, err) => !(err instanceof SessionExpiredError) && !isOfflineFallbackError(err),
    queryFn: async (): Promise<{ mode: "live" | "demo"; items: Sandbox[] }> => {
      try {
        const res = await controlPlaneClient.listSandboxes();
        return { mode: "live", items: res.sandboxes };
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          throw err;
        }
        if (isOfflineFallbackError(err)) {
          return { mode: "demo", items: INITIAL_SANDBOXES };
        }
        throw err;
      }
    },
    refetchIntervalInBackground: false,
    refetchInterval: (q) => {
      if (q.state.error instanceof SessionExpiredError) return false;
      const items = q.state.data?.items ?? [];
      if (q.state.data?.mode !== "live") return false;
      const hasInFlight = items.some((s) => {
        const p = normalizeKennelPhase(s.rawPhase, s.deletionTimestamp);
        return p === "provisioning" || p === "terminating";
      });
      return hasInFlight ? 3000 : 30000;
    },
  });

  useEffect(() => {
    if (query.error instanceof SessionExpiredError) {
      setSessionExpired(true);
    } else if (query.isSuccess) {
      setSessionExpired(false);
    }
  }, [query.error, query.isSuccess]);

  const markSessionExpired = useCallback(() => setSessionExpired(true), []);
  const clearSessionExpired = useCallback(() => setSessionExpired(false), []);

  // Stay in live mode if a session expires rather than masking it as demo fixtures.
  const mode: "live" | "demo" =
    sessionExpired || query.error instanceof SessionExpiredError
      ? "live"
      : (query.data?.mode ?? "demo");

  const sandboxes = useMemo(() => {
    if (mode === "live" && query.data?.items) return query.data.items;
    if (mode === "live") return [];
    return localOverrides;
  }, [mode, query.data, localOverrides]);

  return {
    sandboxes,
    mode,
    sessionExpired,
    markSessionExpired,
    clearSessionExpired,
    isLoading: query.isLoading,
    isStaleError: query.isError && !(query.error instanceof SessionExpiredError),
    refetch: query.refetch,
  };
}

export function useProfilesQuery(
  enabled: boolean,
  onSessionExpired?: () => void
) {
  const query = useQuery({
    queryKey: ["profiles"],
    enabled,
    retry: (_count, err) => !(err instanceof SessionExpiredError) && !isOfflineFallbackError(err),
    queryFn: async (): Promise<ProfileSummary[]> => {
      try {
        const res = await controlPlaneClient.listProfiles();
        const profiles = res.profiles ?? [];
        return profiles.length > 0 ? profiles : DEFAULT_PROFILES;
      } catch (err) {
        if (err instanceof SessionExpiredError) throw err;
        if (isOfflineFallbackError(err)) return DEFAULT_PROFILES;
        throw err;
      }
    },
  });

  useEffect(() => {
    if (query.error instanceof SessionExpiredError) {
      onSessionExpired?.();
    }
  }, [query.error, onSessionExpired]);

  return {
    profiles: enabled && query.data ? query.data : DEFAULT_PROFILES,
    isLoading: enabled && query.isLoading,
    error: query.error,
  };
}

export function useApiKeysQuery(
  enabled: boolean,
  onSessionExpired?: () => void
) {
  const query = useQuery({
    queryKey: ["api-keys"],
    enabled,
    retry: (_count, err) => !(err instanceof SessionExpiredError) && !isOfflineFallbackError(err),
    queryFn: async (): Promise<ApiKeySummary[]> => {
      try {
        const res = await controlPlaneClient.listApiKeys();
        return res.keys ?? [];
      } catch (err) {
        if (err instanceof SessionExpiredError) throw err;
        if (isOfflineFallbackError(err)) return INITIAL_API_KEYS;
        throw err;
      }
    },
  });

  useEffect(() => {
    if (query.error instanceof SessionExpiredError) {
      onSessionExpired?.();
    }
  }, [query.error, onSessionExpired]);

  return {
    keys: query.data,
    isLoading: enabled && query.isLoading,
    error: query.error,
    refetch: query.refetch,
  };
}

export function useSandboxMutations(onSessionExpired?: () => void) {
  const queryClient = useQueryClient();

  const handleError = (err: unknown) => {
    if (err instanceof SessionExpiredError) {
      onSessionExpired?.();
    }
  };

  const invalidateSandboxes = () =>
    queryClient.invalidateQueries({ queryKey: ["sandboxes"] });

  const suspendMutation = useMutation({
    mutationFn: ({ namespace, kennelName }: { namespace: string; kennelName: string }) =>
      controlPlaneClient.suspendSandbox(namespace, kennelName),
    onSuccess: () => void invalidateSandboxes(),
    onError: handleError,
  });

  const resumeMutation = useMutation({
    mutationFn: ({ namespace, kennelName }: { namespace: string; kennelName: string }) =>
      controlPlaneClient.resumeSandbox(namespace, kennelName),
    onSuccess: () => void invalidateSandboxes(),
    onError: handleError,
  });

  const deleteMutation = useMutation({
    mutationFn: ({ namespace, kennelName }: { namespace: string; kennelName: string }) =>
      controlPlaneClient.deleteSandbox(namespace, kennelName, { dryRun: false }),
    onSuccess: () => void invalidateSandboxes(),
    onError: handleError,
  });

  return {
    suspendMutation,
    resumeMutation,
    deleteMutation,
    invalidateSandboxes,
  };
}
