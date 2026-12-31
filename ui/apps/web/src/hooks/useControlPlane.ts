import {
  ControlPlaneApiError,
  ControlPlaneClient,
  DEFAULT_PROFILES,
  INITIAL_SANDBOXES,
  isOfflineFallbackError,
  normalizeKennelPhase,
  SessionExpiredError,
  type ActivitySummaryResponse,
  type AdminUserSummary,
  type ApiKeySummary,
  type CurrentUserResponse,
  type PresetSummary,
  type ProfileSummary,
  type Sandbox,
  type TeamSummary,
  type UserMeResponse,
} from "@agent-farm/core";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useState } from "react";

export const controlPlaneClient = new ControlPlaneClient();

export const MAX_QUERY_RETRIES = 2;

/**
 * Bounded retry policy for TanStack Query v5:
 * - Never retries 401 SessionExpiredError
 * - Never retries offline/dev-server fallback errors
 * - Never retries 4xx ControlPlaneApiError responses (client/authz/not-found errors)
 * - Bounds retries for transient 5xx/unexpected errors to `maxRetries` (default 2)
 */
export function shouldRetryQuery(
  failureCount: number,
  err: unknown,
  maxRetries: number = MAX_QUERY_RETRIES
): boolean {
  if (failureCount >= maxRetries) return false;
  if (err instanceof SessionExpiredError) return false;
  if (isOfflineFallbackError(err)) return false;
  if (err instanceof ControlPlaneApiError && err.status >= 400 && err.status < 500) {
    return false;
  }
  return true;
}

export function resolveSandboxesMode(state: {
  sessionExpired: boolean;
  dataMode?: "live" | "demo";
  isError: boolean;
  error: unknown;
  failureReason: unknown;
}): "live" | "demo" {
  if (
    state.sessionExpired ||
    state.isError ||
    state.error instanceof SessionExpiredError ||
    state.error instanceof ControlPlaneApiError ||
    state.failureReason instanceof SessionExpiredError ||
    state.failureReason instanceof ControlPlaneApiError
  ) {
    return "live";
  }
  return state.dataMode ?? "demo";
}

export function selectVisibleSandboxes(params: {
  mode: "live" | "demo";
  data?: { mode: "live" | "demo"; items: Sandbox[] };
  localOverrides: Sandbox[];
}): Sandbox[] {
  if (params.mode === "live" && params.data?.mode === "live") {
    return params.data.items;
  }
  if (params.mode === "live") {
    return [];
  }
  return params.localOverrides;
}

export async function fetchSandboxesForQuery(
  client: Pick<ControlPlaneClient, "listSandboxes"> = controlPlaneClient
): Promise<{ mode: "live" | "demo"; items: Sandbox[] }> {
  try {
    const res = await client.listSandboxes();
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
}

export async function fetchProfilesForQuery(
  client: Pick<ControlPlaneClient, "listProfiles"> = controlPlaneClient
): Promise<ProfileSummary[]> {
  try {
    const res = await client.listProfiles();
    const profiles = res.profiles ?? [];
    return profiles.length > 0 ? profiles : DEFAULT_PROFILES;
  } catch (err) {
    if (err instanceof SessionExpiredError) throw err;
    if (isOfflineFallbackError(err)) return DEFAULT_PROFILES;
    throw err;
  }
}

export async function fetchApiKeysForQuery(
  client: Pick<ControlPlaneClient, "listApiKeys"> = controlPlaneClient
): Promise<ApiKeySummary[]> {
  const res = await client.listApiKeys();
  return res.keys ?? [];
}

export async function fetchCurrentUserForQuery(
  client: Pick<ControlPlaneClient, "getCurrentUser" | "getAuthMe"> = controlPlaneClient
): Promise<CurrentUserResponse | null> {
  try {
    return await client.getCurrentUser();
  } catch (err) {
    if (err instanceof SessionExpiredError) throw err;
    // User not yet onboarded (404): fall back to /auth/me so authenticated platform admins
    // without a User CR still resolve isAdmin cleanly.
    if (err instanceof ControlPlaneApiError && err.status === 404) {
      try {
        const me = await client.getAuthMe();
        if (!me?.authenticated || !me.caller?.subject) {
          return null;
        }
        return {
          name: "",
          namespace: "",
          subject: me.caller.subject,
          email: me.caller.email ?? "",
          team: me.caller.team,
          displayName: me.caller.displayName,
          isAdmin: Boolean(me.isAdmin),
        };
      } catch (meErr) {
        if (meErr instanceof SessionExpiredError) throw meErr;
        if (
          (meErr instanceof ControlPlaneApiError && meErr.status === 404) ||
          isOfflineFallbackError(meErr)
        ) {
          return null;
        }
        throw meErr;
      }
    }
    if (isOfflineFallbackError(err)) {
      return null;
    }
    throw err;
  }
}

export interface UserMeQueryResult {
  onboarded: boolean;
  user: UserMeResponse | null;
}

export async function fetchUserMeForQuery(
  client: Pick<ControlPlaneClient, "getMe"> = controlPlaneClient
): Promise<UserMeQueryResult> {
  try {
    const user = await client.getMe();
    return { onboarded: true, user };
  } catch (err) {
    if (err instanceof ControlPlaneApiError && err.status === 404) {
      return { onboarded: false, user: null };
    }
    throw err;
  }
}

export function shouldPollUserMe(result: UserMeQueryResult | undefined): boolean {
  if (!result || !result.onboarded || !result.user) return false;
  const conditions = result.user.conditions ?? [];
  const terminating = conditions.find((c) => c.type === "NamespaceTerminating");
  if (terminating?.status === "True") return false;
  const ready = conditions.find((c) => c.type === "Ready");
  if (ready?.reason === "NamespaceTerminating") return false;
  return ready?.status !== "True";
}

export async function fetchPresetsForQuery(
  client: Pick<ControlPlaneClient, "listPresets"> = controlPlaneClient
): Promise<PresetSummary[]> {
  const res = await client.listPresets();
  return res.presets ?? [];
}

export async function fetchActivitySummaryForQuery(
  client: Pick<ControlPlaneClient, "getActivitySummary"> = controlPlaneClient
): Promise<ActivitySummaryResponse> {
  return client.getActivitySummary();
}

export async function fetchAdminTeamsForQuery(
  client: Pick<ControlPlaneClient, "listAdminTeams"> = controlPlaneClient
): Promise<TeamSummary[]> {
  const res = await client.listAdminTeams();
  return res.teams ?? [];
}

export async function fetchAdminUsersForQuery(
  client: Pick<ControlPlaneClient, "listAdminUsers"> = controlPlaneClient
): Promise<AdminUserSummary[]> {
  const res = await client.listAdminUsers();
  return res.users ?? [];
}

/**
 * Queries live /v1/sandboxes from sandbox-controlplane when available,
 * falling back cleanly to standalone demo fixtures ONLY on network/unreachable
 * errors (or non-JSON dev-server responses).
 *
 * 401 SessionExpiredError and live non-offline API errors (e.g., 403/500) are
 * NEVER swallowed into demo mode: they stay in live mode and surface errors cleanly.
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
    retry: shouldRetryQuery,
    queryFn: () => fetchSandboxesForQuery(controlPlaneClient),
    refetchIntervalInBackground: false,
    refetchInterval: (q) => {
      if (q.state.error instanceof SessionExpiredError) return false;
      if (
        q.state.error instanceof ControlPlaneApiError &&
        q.state.error.status >= 400 &&
        q.state.error.status < 500
      ) {
        return false;
      }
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

  // Stay in live mode on session expiry or live non-offline API errors rather than
  // masquerading as demo fixtures.
  const mode = resolveSandboxesMode({
    sessionExpired,
    dataMode: query.data?.mode,
    isError: query.isError,
    error: query.error,
    failureReason: query.failureReason,
  });

  const sandboxes = useMemo(
    () =>
      selectVisibleSandboxes({
        mode,
        data: query.data,
        localOverrides,
      }),
    [mode, query.data, localOverrides]
  );

  const isStaleError = query.isError && !(query.error instanceof SessionExpiredError);

  return {
    sandboxes,
    mode,
    sessionExpired,
    markSessionExpired,
    clearSessionExpired,
    isLoading: query.isLoading,
    isStaleError,
    error: isStaleError ? query.error : null,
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
    retry: shouldRetryQuery,
    queryFn: () => fetchProfilesForQuery(controlPlaneClient),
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
    retry: shouldRetryQuery,
    queryFn: () => fetchApiKeysForQuery(controlPlaneClient),
  });

  useEffect(() => {
    if (query.error instanceof SessionExpiredError) {
      onSessionExpired?.();
    }
  }, [query.error, onSessionExpired]);

  return {
    keys: query.data,
    isLoading: enabled && query.isLoading,
    isError: enabled && query.isError,
    error: query.error,
    refetch: query.refetch,
  };
}

export function useUserMeQuery(
  enabled: boolean,
  onSessionExpired?: () => void
) {
  const query = useQuery({
    queryKey: ["user-me"],
    enabled,
    retry: shouldRetryQuery,
    queryFn: () => fetchUserMeForQuery(controlPlaneClient),
    refetchIntervalInBackground: false,
    refetchInterval: (q) => {
      if (q.state.error instanceof SessionExpiredError) return false;
      if (
        q.state.error instanceof ControlPlaneApiError &&
        q.state.error.status >= 400 &&
        q.state.error.status < 500
      ) {
        return false;
      }
      return shouldPollUserMe(q.state.data) ? 3000 : false;
    },
  });

  useEffect(() => {
    if (query.error instanceof SessionExpiredError) {
      onSessionExpired?.();
    }
  }, [query.error, onSessionExpired]);

  return {
    data: enabled ? query.data : undefined,
    onboarded: enabled ? (query.data?.onboarded ?? false) : false,
    user: enabled ? (query.data?.user ?? null) : null,
    isLoading: enabled && query.isLoading,
    isFetching: enabled && query.isFetching,
    isError: enabled && query.isError,
    error: enabled ? query.error : null,
    refetch: query.refetch,
  };
}

export function useCurrentUserQuery(
  enabled: boolean,
  onSessionExpired?: () => void
) {
  const query = useQuery({
    queryKey: ["current-user"],
    enabled,
    retry: shouldRetryQuery,
    queryFn: () => fetchCurrentUserForQuery(controlPlaneClient),
  });

  useEffect(() => {
    if (query.error instanceof SessionExpiredError) {
      onSessionExpired?.();
    }
  }, [query.error, onSessionExpired]);

  return {
    user: enabled ? (query.data ?? null) : null,
    isAdmin: enabled ? Boolean(query.data?.isAdmin) : false,
    isLoading: enabled && query.isLoading,
    error: query.error,
    refetch: query.refetch,
  };
}

export function usePresetsQuery(
  enabled: boolean,
  onSessionExpired?: () => void
) {
  const query = useQuery({
    queryKey: ["presets"],
    enabled,
    retry: shouldRetryQuery,
    queryFn: () => fetchPresetsForQuery(controlPlaneClient),
  });

  useEffect(() => {
    if (query.error instanceof SessionExpiredError) {
      onSessionExpired?.();
    }
  }, [query.error, onSessionExpired]);

  return {
    presets: query.data,
    isLoading: enabled && query.isLoading,
    isError: enabled && query.isError,
    error: query.error,
    refetch: query.refetch,
  };
}

export function useActivitySummaryQuery(
  enabled: boolean,
  onSessionExpired?: () => void
) {
  const query = useQuery({
    queryKey: ["health-activity"],
    enabled,
    retry: shouldRetryQuery,
    queryFn: () => fetchActivitySummaryForQuery(controlPlaneClient),
    refetchIntervalInBackground: false,
    refetchInterval: (q) => {
      if (!enabled) return false;
      if (q.state.error instanceof SessionExpiredError) return false;
      if (
        q.state.error instanceof ControlPlaneApiError &&
        q.state.error.status >= 400 &&
        q.state.error.status < 500
      ) {
        return false;
      }
      const data = q.state.data;
      const hasStuck =
        (data?.quota.terminating ?? 0) > 0 ||
        (data?.stuckDependencies ?? []).some((d) => d.count > 0);
      return hasStuck ? 5000 : 30000;
    },
  });

  useEffect(() => {
    if (query.error instanceof SessionExpiredError) {
      onSessionExpired?.();
    }
  }, [query.error, onSessionExpired]);

  return {
    summary: query.data,
    isLoading: enabled && query.isLoading,
    isFetching: enabled && query.isFetching,
    isError: enabled && query.isError,
    error: query.error,
    refetch: query.refetch,
  };
}

export function useAdminTeamsQuery(
  enabled: boolean,
  onSessionExpired?: () => void
) {
  const query = useQuery({
    queryKey: ["admin-teams"],
    enabled,
    retry: shouldRetryQuery,
    queryFn: () => fetchAdminTeamsForQuery(controlPlaneClient),
  });

  useEffect(() => {
    if (query.error instanceof SessionExpiredError) {
      onSessionExpired?.();
    }
  }, [query.error, onSessionExpired]);

  return {
    teams: query.data,
    isLoading: enabled && query.isLoading,
    isError: enabled && query.isError,
    error: query.error,
    refetch: query.refetch,
  };
}

export function useAdminUsersQuery(
  enabled: boolean,
  onSessionExpired?: () => void
) {
  const query = useQuery({
    queryKey: ["admin-users"],
    enabled,
    retry: shouldRetryQuery,
    queryFn: () => fetchAdminUsersForQuery(controlPlaneClient),
  });

  useEffect(() => {
    if (query.error instanceof SessionExpiredError) {
      onSessionExpired?.();
    }
  }, [query.error, onSessionExpired]);

  return {
    users: query.data,
    isLoading: enabled && query.isLoading,
    isError: enabled && query.isError,
    error: query.error,
    refetch: query.refetch,
  };
}

export function retryAuthQueries(
  queryClient: Pick<ReturnType<typeof useQueryClient>, "invalidateQueries">,
  clearSessionExpired: () => void
): void {
  clearSessionExpired();
  void queryClient.invalidateQueries();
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
