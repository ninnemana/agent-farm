import {
  formatScopedHandle,
  FULL_USER_NAMESPACE,
  INITIAL_SANDBOXES,
  normalizeKennelPhase,
  SessionExpiredError,
  type Sandbox,
  type VisualPhase,
} from "@agent-farm/core";
import {
  Activity,
  AlertTriangle,
  Clock,
  KeyRound,
  Layers,
  LayoutGrid,
  MessageSquare,
  PanelLeft,
  Pause,
  Plug,
  Plus,
  Search,
  Settings,
  Shield,
  Trash2,
  X,
} from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { DeleteSandboxDialog } from "./components/DeleteSandboxDialog.tsx";
import { PhaseBadge } from "./components/PhaseBadge.tsx";
import type { ThemePreference } from "./components/SettingsView.tsx";
import { WhyInspector } from "./components/WhyInspector.tsx";
import {
  retryAuthQueries,
  useCurrentUserQuery,
  useSandboxesQuery,
  useSandboxMutations,
  useUserMeQuery,
} from "./hooks/useControlPlane.ts";
import { parseRoute, routeToPath, type AppRoute } from "./router.ts";

const CreateSandboxView = lazy(() =>
  import("./components/CreateSandboxView.tsx").then((m) => ({ default: m.CreateSandboxView }))
);
const SandboxChat = lazy(() =>
  import("./components/SandboxChat.tsx").then((m) => ({ default: m.SandboxChat }))
);
const ConnectClientsView = lazy(() =>
  import("./components/ConnectClientsView.tsx").then((m) => ({ default: m.ConnectClientsView }))
);
const ApiKeysView = lazy(() =>
  import("./components/ApiKeysView.tsx").then((m) => ({ default: m.ApiKeysView }))
);
const OnboardingView = lazy(() =>
  import("./components/OnboardingView.tsx").then((m) => ({ default: m.OnboardingView }))
);
const SettingsView = lazy(() =>
  import("./components/SettingsView.tsx").then((m) => ({ default: m.SettingsView }))
);
const PresetsView = lazy(() =>
  import("./components/PresetsView.tsx").then((m) => ({ default: m.PresetsView }))
);
const HealthView = lazy(() =>
  import("./components/HealthView.tsx").then((m) => ({ default: m.HealthView }))
);
const AdminTeamsView = lazy(() =>
  import("./components/AdminTeamsView.tsx").then((m) => ({ default: m.AdminTeamsView }))
);

type PhaseFilter = "all" | "idle" | VisualPhase;

function ViewFallback() {
  return (
    <div className="flex flex-1 flex-col gap-3 bg-card p-6" role="status" aria-busy="true">
      <span className="sr-only">Loading view</span>
      <div className="h-6 w-48 rounded bg-muted" aria-hidden="true" />
      <div className="h-24 w-full rounded bg-muted" aria-hidden="true" />
      <div className="h-24 w-full rounded bg-muted" aria-hidden="true" />
    </div>
  );
}

export function App() {
  const [localSandboxes, setLocalSandboxes] = useState<Sandbox[]>(INITIAL_SANDBOXES);
  const {
    sandboxes,
    mode: dataMode,
    sessionExpired,
    markSessionExpired,
    clearSessionExpired,
    isLoading,
    isStaleError,
    error: sandboxesError,
    refetch,
  } = useSandboxesQuery(localSandboxes);
  const { suspendMutation, resumeMutation, deleteMutation, invalidateSandboxes } =
    useSandboxMutations(markSessionExpired);
  const {
    user: currentUser,
    isAdmin: liveIsAdmin,
    isLoading: isCurrentUserLoading,
  } = useCurrentUserQuery(dataMode === "live" && !sessionExpired, markSessionExpired);
  const showAdminSidebarItem = dataMode !== "live" || liveIsAdmin;
  const { user: liveUser, isLoading: isUserLoading } = useUserMeQuery(
    dataMode === "live" && !sessionExpired,
    markSessionExpired
  );
  const setSandboxes = setLocalSandboxes;

  const queryClient = useQueryClient();

  const handleRetryAuth = useCallback(() => {
    retryAuthQueries(queryClient, clearSessionExpired);
  }, [clearSessionExpired, queryClient]);

  const [route, setRoute] = useState<AppRoute>(() =>
    typeof window !== "undefined"
      ? parseRoute(window.location.pathname, window.location.search)
      : { view: "sandboxes" }
  );
  const [selectedId, setSelectedId] = useState<string | null>("ml-eval");
  const [deletingSandbox, setDeletingSandbox] = useState<Sandbox | null>(null);
  const [sidebarExpanded, setSidebarExpanded] = useState<boolean>(false);
  const [phaseFilter, setPhaseFilter] = useState<PhaseFilter>("all");
  const [query, setQuery] = useState("");
  const [themePref, setThemePref] = useState<ThemePreference>("system");
  const [toast, setToast] = useState<{ text: string; tone: "info" | "error" } | null>(null);
  const [announcement, setAnnouncement] = useState("");
  const searchInputRef = useRef<HTMLInputElement | null>(null);
  const toastTimerRef = useRef<number | null>(null);

  const navigate = useCallback((next: AppRoute) => {
    setRoute(next);
    if (typeof window !== "undefined") {
      const targetPath = routeToPath(next);
      if (window.location.pathname + window.location.search !== targetPath) {
        window.history.pushState(null, "", targetPath);
      }
    }
  }, []);

  useEffect(() => {
    const onPopState = () => {
      setRoute(parseRoute(window.location.pathname, window.location.search));
    };
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, []);

  useEffect(() => {
    const root = document.documentElement;
    if (themePref === "dark") {
      root.classList.add("dark");
      root.classList.remove("light");
    } else if (themePref === "light") {
      root.classList.add("light");
      root.classList.remove("dark");
    } else {
      root.classList.remove("dark", "light");
    }
  }, [themePref]);

  const effectiveDark =
    themePref === "dark" ||
    (themePref === "system" &&
      typeof window !== "undefined" &&
      window.matchMedia("(prefers-color-scheme: dark)").matches);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        navigate({ view: "sandboxes" });
        window.setTimeout(() => searchInputRef.current?.focus(), 0);
      } else if (e.key === "Escape") {
        if (deletingSandbox) {
          setDeletingSandbox(null);
          return;
        }
        if (document.activeElement === searchInputRef.current && query) {
          setQuery("");
          return;
        }
        const tag = (e.target as HTMLElement | null)?.tagName;
        if (tag === "INPUT" || tag === "SELECT" || tag === "TEXTAREA") return;
        if (route.view === "sandboxes" && selectedId) {
          setSelectedId(null);
          setSidebarExpanded(true);
        }
      }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [query, selectedId, route.view, deletingSandbox, navigate]);

  const notify = (text: string, tone: "info" | "error" = "info") => {
    setAnnouncement("");
    window.setTimeout(() => setAnnouncement(text), 20);
    setToast({ text, tone });
    if (toastTimerRef.current) window.clearTimeout(toastTimerRef.current);
    if (tone !== "error") {
      toastTimerRef.current = window.setTimeout(() => setToast(null), 2600);
    }
  };

  const filteredSandboxes = useMemo(() => {
    const q = query.trim().toLowerCase();
    return sandboxes.filter((s) => {
      const vp = normalizeKennelPhase(s.rawPhase, s.deletionTimestamp);
      const phaseOk =
        phaseFilter === "all"
          ? true
          : phaseFilter === "idle"
            ? vp === "suspended" || vp === "terminating"
            : vp === phaseFilter;
      if (!phaseOk) return false;
      if (!q) return true;
      const haystack = [
        s.id,
        formatScopedHandle(s),
        s.profile,
        s.repoDisplay,
        s.requestId,
        s.namespace,
        s.gatewayKeyRef,
      ]
        .join(" ")
        .toLowerCase();
      return haystack.includes(q);
    });
  }, [sandboxes, phaseFilter, query]);

  const selectedSandbox = sandboxes.find((s) => s.id === selectedId) ?? null;

  const activeWorkspaceSandbox = useMemo(() => {
    const targetId =
      route.view === "chat" || route.view === "connect" ? route.sandboxId : undefined;
    if (targetId) {
      const found = sandboxes.find((s) => s.id === targetId);
      if (found) return found;
    }
    return (
      sandboxes.find(
        (s) => normalizeKennelPhase(s.rawPhase, s.deletionTimestamp) === "ready"
      ) ?? sandboxes[0]
    );
  }, [route, sandboxes]);

  const activeUserNamespace = dataMode === "live" ? liveUser?.namespace : FULL_USER_NAMESPACE;
  const isForeignTeamLeadView =
    (route.view === "chat" || route.view === "connect") &&
    Boolean(route.namespace && activeUserNamespace && route.namespace !== activeUserNamespace);

  const handleConfirmDelete = async (target: Sandbox) => {
    if (dataMode === "live") {
      if (deleteMutation.isPending) return;
      try {
        await deleteMutation.mutateAsync({
          namespace: target.namespace,
          kennelName: target.id,
        });
        setDeletingSandbox(null);
        setSelectedId(target.id);
        notify(`Deletion started for ${target.id} (Terminating — finalizer holds quota slot up to 5m)`);
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          markSessionExpired();
        } else {
          notify(err instanceof Error ? err.message : `Failed to delete ${target.id}`, "error");
        }
      }
      return;
    }

    setSandboxes((prev) =>
      prev.map((s) =>
        s.id === target.id
          ? {
              ...s,
              rawPhase: "Deleting",
              deletionTimestamp: new Date().toISOString(),
              expiresIn: "~5m left",
              expiresUrgent: false,
              diagnosis: {
                title: "Terminating — holds 1 quota slot",
                body: "Finalizer cleanup: GatewayKey → presets ConfigMap & ExternalSecret → upstream Sandbox (bounded 5m timeout).",
                severity: "info",
              },
              conditions: [
                {
                  type: "Ready",
                  label: "Deletion in progress",
                  status: "False",
                  reason: "Terminating (finalizers running)",
                  lastTransitionTime: "just now",
                  observedGeneration: s.generation,
                },
              ],
            }
          : s
      )
    );
    setDeletingSandbox(null);
    setSelectedId(target.id);
    notify(`Deletion started for ${target.id} (Terminating — finalizer holds quota slot up to 5m)`);
  };

  const handleResume = async (target: Sandbox) => {
    if (dataMode === "live") {
      try {
        await resumeMutation.mutateAsync({
          namespace: target.namespace,
          kennelName: target.id,
        });
        notify(`Resumed ${target.id} (operatingMode patched to Running)`);
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          markSessionExpired();
        } else {
          notify(err instanceof Error ? err.message : `Failed to resume ${target.id}`, "error");
        }
      }
      return;
    }

    setSandboxes((prev) =>
      prev.map((s) =>
        s.id === target.id
          ? {
              ...s,
              rawPhase: "Ready",
              generation: s.generation + 1,
              observedGeneration: s.generation + 1,
              conditions: s.conditions.map((c) =>
                c.type === "Ready"
                  ? {
                      ...c,
                      label: "Sandbox ready (URL port 7681)",
                      status: "True",
                      reason: "SandboxReady",
                      lastTransitionTime: "just now",
                      observedGeneration: s.generation + 1,
                    }
                  : c
              ),
            }
          : s
      )
    );
    notify(`Resumed ${target.id} (operatingMode patched to Running)`);
  };

  const handleSuspend = async (target: Sandbox) => {
    if (dataMode === "live") {
      try {
        await suspendMutation.mutateAsync({
          namespace: target.namespace,
          kennelName: target.id,
        });
        notify(`Suspended ${target.id} (workspace retained)`);
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          markSessionExpired();
        } else {
          notify(err instanceof Error ? err.message : `Failed to suspend ${target.id}`, "error");
        }
      }
      return;
    }

    setSandboxes((prev) =>
      prev.map((s) =>
        s.id === target.id
          ? {
              ...s,
              rawPhase: "Suspended",
              generation: s.generation + 1,
              observedGeneration: s.generation + 1,
              conditions: s.conditions.map((c) =>
                c.type === "Ready"
                  ? {
                      ...c,
                      label: "Operating mode suspended",
                      status: "False",
                      reason: "Suspended (workspace retained)",
                      lastTransitionTime: "just now",
                      observedGeneration: s.generation + 1,
                    }
                  : c
              ),
            }
          : s
      )
    );
    notify(`Suspended ${target.id} (workspace retained)`);
  };

  const terminatingCount = sandboxes.filter(
    (s) => normalizeKennelPhase(s.rawPhase, s.deletionTimestamp) === "terminating"
  ).length;
  const failedCount = sandboxes.filter(
    (s) => normalizeKennelPhase(s.rawPhase, s.deletionTimestamp) === "failed"
  ).length;
  const readyCount = sandboxes.filter(
    (s) => normalizeKennelPhase(s.rawPhase, s.deletionTimestamp) === "ready"
  ).length;

  return (
    <div className="flex min-h-dvh flex-col bg-background text-foreground">
      <a
        href="#main-content"
        className="sr-only focus:not-sr-only focus:fixed focus:left-4 focus:top-2 focus:z-70 focus:rounded-md focus:bg-primary focus:px-3 focus:py-2 focus:text-primary-foreground"
      >
        Skip to main content
      </a>
      <div className="sr-only" aria-live="polite" aria-atomic="true">
        {announcement}
      </div>

      {deletingSandbox ? (
        <DeleteSandboxDialog
          sandbox={deletingSandbox}
          dataMode={dataMode}
          isDeleting={deleteMutation.isPending}
          onSessionExpired={markSessionExpired}
          onCancel={() => setDeletingSandbox(null)}
          onConfirm={(target) => void handleConfirmDelete(target)}
        />
      ) : null}

      {toast ? (
        <div
          className={`fixed bottom-20 right-4 z-70 inline-flex max-w-[min(360px,calc(100vw-32px))] items-center gap-2 rounded-md border px-3.5 py-2.5 text-xs font-medium shadow-modal md:bottom-4 ${
            toast.tone === "error"
              ? "border-status-failed bg-status-failed-bg text-status-failed"
              : "border-border-strong bg-card text-foreground"
          }`}
        >
          <span>{toast.text}</span>
          {toast.tone === "error" ? (
            <button
              type="button"
              onClick={() => setToast(null)}
              aria-label="Dismiss error"
              className="inline-flex h-6 w-6 cursor-pointer items-center justify-center rounded hover:bg-muted"
            >
              <X className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
          ) : null}
        </div>
      ) : null}

      <header className="sticky top-0 z-20 flex min-h-12 flex-wrap items-center justify-between gap-3 border-b border-border bg-card px-4 py-2">
        <button
          type="button"
          onClick={() => navigate({ view: "sandboxes" })}
          className="flex cursor-pointer items-center gap-2 text-sm font-semibold tracking-tight"
        >
          <svg
            className="h-6 w-6 shrink-0"
            viewBox="0 0 24 24"
            fill="none"
            aria-hidden="true"
          >
            <rect x="2" y="2" width="20" height="20" rx="5" fill="var(--af-primary)" />
            <path
              d="M7 16L10.5 8H13.5L17 16M8.8 13H15.2"
              stroke="var(--af-on-primary)"
              strokeWidth="2"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          </svg>
          <span>Agent Farm</span>
        </button>

        <button
          type="button"
          onClick={() => {
            navigate({ view: "sandboxes" });
            window.setTimeout(() => searchInputRef.current?.focus(), 0);
          }}
          aria-keyshortcuts="Meta+K Control+K"
          className="flex h-8 w-full max-w-sm cursor-pointer items-center justify-between gap-2 rounded-md border border-input bg-card px-2.5 text-[13px] text-muted-foreground hover:bg-muted hover:text-foreground sm:w-auto sm:flex-1"
        >
          <span className="inline-flex items-center gap-1.5 truncate">
            <Search className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span className="truncate">Search sandboxes, repos, requestID…</span>
          </span>
          <kbd className="rounded border border-input bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">
            ⌘K
          </kbd>
        </button>

        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => navigate({ view: "settings" })}
            className="hidden h-8 cursor-pointer items-center rounded-md border border-border bg-surface-chrome px-2.5 text-xs font-medium text-foreground hover:bg-muted sm:inline-flex"
          >
            {dataMode === "live"
              ? liveUser?.email || currentUser?.email || liveUser?.subject || "Account"
              : "alex@company.com"}
          </button>
          <button
            type="button"
            onClick={() => setThemePref(effectiveDark ? "light" : "dark")}
            className="inline-flex h-8 cursor-pointer items-center rounded-md border border-input bg-card px-3 text-[13px] font-medium text-foreground hover:bg-muted"
          >
            {effectiveDark ? "Switch to Light" : "Switch to Dark"}
          </button>
        </div>
      </header>

      {sessionExpired ? (
        <div
          role="alert"
          aria-live="assertive"
          className="sticky top-12 z-20 flex flex-wrap items-center justify-between gap-3 border-b border-status-failed-border bg-status-failed-bg px-4 py-2.5 text-xs text-status-failed"
        >
          <div className="flex items-center gap-2 font-medium">
            <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
            <span>
              Session Expired — sign in again to resume live control-plane requests. Unsaved form state is preserved.
            </span>
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={handleRetryAuth}
              className="inline-flex h-7 cursor-pointer items-center rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
            >
              Retry
            </button>
            <a
              href="/auth/login"
              target="_blank"
              rel="noopener noreferrer"
              aria-label="Sign in in a new tab"
              className="inline-flex h-7 items-center rounded-md bg-primary px-2.5 text-xs font-medium text-primary-foreground hover:bg-primary-hover"
            >
              Sign In (new tab)
            </a>
          </div>
        </div>
      ) : isStaleError ? (
        <div
          role="alert"
          aria-live="polite"
          className="sticky top-12 z-20 flex flex-wrap items-center justify-between gap-3 border-b border-status-failed-border bg-status-failed-bg px-4 py-2.5 text-xs text-status-failed"
        >
          <div className="flex items-center gap-2 font-medium">
            <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
            <span>
              Unable to load live sandboxes:{" "}
              {sandboxesError instanceof Error
                ? sandboxesError.message
                : "Control plane request failed."}
            </span>
          </div>
          <button
            type="button"
            onClick={() => void refetch()}
            className="inline-flex h-7 cursor-pointer items-center rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
          >
            Retry
          </button>
        </div>
      ) : null}

      <div className="flex flex-1 flex-col md:flex-row">
        {/* Desktop & Tablet Sidebar (hidden on <768px where 4-tab bottom bar takes over) */}
        <nav
          id="primarySidebar"
          aria-label="Primary"
          className={`hidden shrink-0 flex-col justify-between gap-2 border-r border-border bg-sidebar md:flex ${
            sidebarExpanded ? "w-56 p-3" : "w-14 p-2"
          }`}
        >
          <div className="flex flex-col items-stretch gap-1">
            <div className="mb-1 flex justify-end">
              <button
                type="button"
                onClick={() => setSidebarExpanded((v) => !v)}
                aria-controls="primarySidebar"
                aria-expanded={sidebarExpanded}
                aria-label="Toggle sidebar labels"
                title="Expand or collapse sidebar"
                className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-muted-foreground hover:bg-sidebar-accent hover:text-foreground"
              >
                <PanelLeft className="h-4 w-4" aria-hidden="true" />
              </button>
            </div>

            {(
              [
                {
                  id: "sandboxes",
                  label: "Sandboxes",
                  count: sandboxes.length,
                  Icon: LayoutGrid,
                  go: () => navigate({ view: "sandboxes" }),
                  active: route.view === "sandboxes" || route.view === "new",
                },
                {
                  id: "chat",
                  label: "Chat (OpenUI)",
                  Icon: MessageSquare,
                  go: () => navigate({ view: "chat", sandboxId: activeWorkspaceSandbox?.id }),
                  active: route.view === "chat",
                },
                {
                  id: "connect",
                  label: "Connect Clients",
                  Icon: Plug,
                  go: () =>
                    navigate({
                      view: "connect",
                      sandboxId: activeWorkspaceSandbox?.id ?? "payments-api",
                    }),
                  active: route.view === "connect",
                },
                {
                  id: "keys",
                  label: "API Keys",
                  Icon: KeyRound,
                  go: () => navigate({ view: "keys" }),
                  active: route.view === "keys",
                },
                {
                  id: "settings",
                  label: "Settings",
                  Icon: Settings,
                  go: () => navigate({ view: "settings" }),
                  active: route.view === "settings" || route.view === "onboarding",
                },
              ] as const
            ).map((item) => (
              <button
                key={item.id}
                type="button"
                onClick={item.go}
                aria-current={item.active ? "page" : undefined}
                title={item.label}
                className={`flex h-8 cursor-pointer items-center gap-2 rounded-md px-2 text-[13px] font-medium ${
                  sidebarExpanded ? "justify-between" : "justify-center"
                } ${
                  item.active
                    ? "bg-card text-foreground shadow-[inset_0_0_0_1px_var(--af-border)]"
                    : "text-muted-foreground hover:bg-sidebar-accent hover:text-foreground"
                }`}
              >
                <span className="inline-flex items-center gap-2">
                  <item.Icon className="h-4 w-4 shrink-0" aria-hidden="true" />
                  <span className={sidebarExpanded ? "inline" : "sr-only"}>{item.label}</span>
                </span>
                {sidebarExpanded && "count" in item ? (
                  <span className="font-mono text-xs tabular-nums">{item.count}</span>
                ) : null}
              </button>
            ))}

            <div className="my-2 h-px bg-border" aria-hidden="true" />

            {[
              {
                id: "presets",
                label: "Presets",
                Icon: Layers,
                go: () => navigate({ view: "presets" }),
                active: route.view === "presets",
                visible: true,
              },
              {
                id: "health",
                label: "Activity & Health",
                Icon: Activity,
                go: () => navigate({ view: "health" }),
                active: route.view === "health",
                visible: true,
              },
              {
                id: "admin-teams",
                label: dataMode === "live" ? "Teams (Admin)" : "Teams (Admin Preview)",
                Icon: Shield,
                go: () => navigate({ view: "admin-teams" }),
                active: route.view === "admin-teams",
                visible: showAdminSidebarItem,
              },
            ]
              .filter((item) => item.visible)
              .map((item) => (
                <button
                  key={item.id}
                  type="button"
                  onClick={item.go}
                  aria-current={item.active ? "page" : undefined}
                  title={item.label}
                  className={`flex h-8 cursor-pointer items-center gap-2 rounded-md px-2 text-[13px] font-medium ${
                    sidebarExpanded ? "justify-start" : "justify-center"
                  } ${
                    item.active
                      ? "bg-card text-foreground shadow-[inset_0_0_0_1px_var(--af-border)]"
                      : "text-muted-foreground hover:bg-sidebar-accent hover:text-foreground"
                  }`}
                >
                  <item.Icon className="h-4 w-4 shrink-0" aria-hidden="true" />
                  <span className={sidebarExpanded ? "inline" : "sr-only"}>{item.label}</span>
                </button>
              ))}
          </div>
        </nav>

        <main id="main-content" className="flex min-w-0 flex-1 flex-col pb-20 md:pb-0 lg:flex-row">
          {isForeignTeamLeadView ? (
            <div className="w-full border-b border-border bg-muted px-4 py-2 text-xs text-muted-foreground lg:hidden">
              Read-only Team Lead view for namespace <code className="font-mono">{route.namespace}</code>.
            </div>
          ) : null}

          <Suspense fallback={<ViewFallback />}>
            {route.view === "new" ? (
              <CreateSandboxView
                existingIds={sandboxes.map((s) => s.id)}
                quotaUsed={sandboxes.length}
                quotaLimit={5}
                dataMode={dataMode}
                onSessionExpired={markSessionExpired}
                onCancel={() => navigate({ view: "sandboxes" })}
                onCreated={(created) => {
                  if (dataMode === "live") {
                    void invalidateSandboxes();
                  } else {
                    setSandboxes((prev) => [created, ...prev]);
                  }
                  setSelectedId(created.id);
                  navigate({ view: "sandboxes" });
                }}
                onNotify={notify}
              />
            ) : route.view === "chat" && activeWorkspaceSandbox ? (
              <SandboxChat
                key={`${dataMode}:${activeWorkspaceSandbox.namespace}/${activeWorkspaceSandbox.id}`}
                sandbox={activeWorkspaceSandbox}
                dataMode={dataMode}
                onSessionExpired={markSessionExpired}
                onBack={() => navigate({ view: "sandboxes" })}
                onNotify={notify}
              />
            ) : route.view === "connect" && activeWorkspaceSandbox ? (
              <ConnectClientsView
                key={`${dataMode}:${activeWorkspaceSandbox.namespace}/${activeWorkspaceSandbox.id}`}
                sandbox={activeWorkspaceSandbox}
                dataMode={dataMode}
                onSessionExpired={markSessionExpired}
                onBack={() => navigate({ view: "sandboxes" })}
                onNotify={notify}
              />
            ) : route.view === "keys" ? (
              <ApiKeysView
                dataMode={dataMode}
                onSessionExpired={markSessionExpired}
                onNotify={notify}
              />
            ) : route.view === "onboarding" ? (
              <OnboardingView
                dataMode={dataMode}
                onSessionExpired={markSessionExpired}
                onContinue={() => navigate({ view: "sandboxes" })}
                onNotify={notify}
              />
            ) : route.view === "settings" ? (
              <SettingsView
                dataMode={dataMode}
                user={liveUser}
                isUserLoading={isUserLoading}
                onSessionExpired={markSessionExpired}
                quotaUsed={sandboxes.length}
                terminatingCount={terminatingCount}
                quotaLimit={5}
                themePref={themePref}
                onThemeChange={(pref) => {
                  setThemePref(pref);
                  notify(`Theme set to ${pref}`);
                }}
                onOpenOnboarding={() => navigate({ view: "onboarding" })}
                onNotify={notify}
              />
            ) : route.view === "presets" ? (
              <PresetsView
                dataMode={dataMode}
                onSessionExpired={markSessionExpired}
                onNotify={notify}
              />
            ) : route.view === "health" ? (
              <HealthView
                dataMode={dataMode}
                onSessionExpired={markSessionExpired}
                onNotify={notify}
              />
            ) : route.view === "admin-teams" ? (
              <AdminTeamsView
                dataMode={dataMode}
                isAdmin={liveIsAdmin}
                isAdminLoading={isCurrentUserLoading}
                onSessionExpired={markSessionExpired}
                onOpenSandbox={(namespace, sandboxId) =>
                  navigate({ view: "chat", namespace, sandboxId })
                }
                onNotify={notify}
              />
            ) : (
              <>
                <section className="flex min-w-0 flex-1 flex-col gap-4 bg-card p-4">
                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <div className="flex flex-wrap items-center gap-2.5">
                      <h1 className="text-xl font-semibold tracking-tight text-foreground">
                        Sandboxes
                      </h1>
                      <span className="inline-flex h-6 items-center rounded-full border border-status-provisioning-border bg-status-provisioning-bg px-2.5 text-xs font-medium tabular-nums text-status-provisioning">
                        Quota: {sandboxes.length} / 5 ({terminatingCount} terminating)
                      </span>
                      <span className="inline-flex h-6 items-center rounded-full border border-border bg-muted px-2.5 font-mono text-xs text-muted-foreground">
                        {dataMode === "live" ? "Live API" : "Standalone Fixtures"}
                      </span>
                    </div>
                    <button
                      type="button"
                      onClick={() => navigate({ view: "new" })}
                      className="inline-flex min-h-11 cursor-pointer items-center gap-1.5 rounded-md bg-primary px-3 text-[13px] font-medium text-primary-foreground hover:bg-primary-hover lg:min-h-0 lg:h-8"
                    >
                      <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                      <span>New Sandbox</span>
                    </button>
                  </div>

                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="Filter by phase">
                      {(
                        [
                          { id: "all", label: `All ${sandboxes.length}` },
                          { id: "failed", label: `Failed ${failedCount}`, failed: true },
                          { id: "ready", label: `Ready ${readyCount}` },
                        ] as const
                      ).map((pill) => {
                        const pressed = phaseFilter === pill.id;
                        return (
                          <button
                            key={pill.id}
                            type="button"
                            aria-pressed={pressed}
                            onClick={() => setPhaseFilter(pill.id)}
                            className={`inline-flex min-h-11 cursor-pointer items-center rounded-full border px-3 text-xs font-medium tabular-nums lg:min-h-0 lg:h-7 lg:px-2.5 ${
                              pressed
                                ? "failed" in pill && pill.failed
                                  ? "border-destructive bg-destructive text-destructive-foreground"
                                  : "border-primary bg-primary text-primary-foreground"
                                : "failed" in pill && pill.failed
                                  ? "border-status-failed bg-status-failed-bg text-status-failed"
                                  : "border-input bg-card text-muted-foreground hover:bg-muted hover:text-foreground"
                            }`}
                          >
                            {pill.label}
                          </button>
                        );
                      })}

                      <label htmlFor="phaseSelect" className="sr-only">
                        More lifecycle phases
                      </label>
                      <select
                        id="phaseSelect"
                        value={
                          ["idle", "provisioning", "suspended", "terminating"].includes(phaseFilter)
                            ? phaseFilter
                            : ""
                        }
                        onChange={(e) =>
                          setPhaseFilter((e.target.value as PhaseFilter) || "all")
                        }
                        className="min-h-11 rounded-md border border-input bg-card px-2 text-base text-foreground lg:min-h-0 lg:h-7 lg:text-xs"
                      >
                        <option value="">More phases…</option>
                        <option value="idle">Idle &amp; Terminating</option>
                        <option value="provisioning">Provisioning</option>
                        <option value="suspended">Suspended</option>
                        <option value="terminating">Terminating</option>
                      </select>
                    </div>

                    <div className="w-full sm:w-56">
                      <label htmlFor="tableFilter" className="sr-only">
                        Filter sandboxes by ID, repo, or requestID
                      </label>
                      <input
                        ref={searchInputRef}
                        id="tableFilter"
                        type="search"
                        value={query}
                        onChange={(e) => setQuery(e.target.value)}
                        placeholder="Filter ID, repo, requestID…"
                        className="min-h-11 w-full rounded-md border border-input bg-card px-2.5 text-base text-foreground lg:min-h-0 lg:h-7 lg:text-xs"
                      />
                    </div>
                  </div>

                  {/* Mobile / Tablet Labeled Card List (< 860px / lg:hidden) */}
                  <div className="grid gap-3 lg:hidden">
                    {filteredSandboxes.length === 0 ? (
                      isStaleError && sandboxes.length === 0 ? (
                        <div className="rounded-md border border-status-failed-border bg-status-failed-bg p-6 text-center text-status-failed">
                          <p className="text-xs font-medium">
                            Unable to load live sandboxes
                          </p>
                          <p className="mt-1 text-xs">
                            {sandboxesError instanceof Error
                              ? sandboxesError.message
                              : "Control plane request failed."}
                          </p>
                          <button
                            type="button"
                            onClick={() => void refetch()}
                            className="mt-3 inline-flex min-h-11 cursor-pointer items-center rounded-md border border-input bg-card px-3 text-xs font-medium text-foreground hover:bg-muted"
                          >
                            Retry
                          </button>
                        </div>
                      ) : (
                        <div className="rounded-md border border-dashed border-border-strong p-6 text-center">
                          <p className="text-xs font-medium text-foreground">
                            No sandboxes match your filter
                          </p>
                          <button
                            type="button"
                            onClick={() => {
                              setPhaseFilter("all");
                              setQuery("");
                            }}
                            className="mt-2 inline-flex min-h-11 cursor-pointer items-center rounded-md border border-input bg-card px-3 text-xs font-medium"
                          >
                            Clear Filters
                          </button>
                        </div>
                      )
                    ) : (
                      filteredSandboxes.map((s) => {
                        const vp = normalizeKennelPhase(s.rawPhase, s.deletionTimestamp);
                        const isSelected = selectedId === s.id;
                        return (
                          <article
                            key={`card-${s.id}`}
                            className={`grid gap-2 rounded-md border p-3.5 ${
                              isSelected ? "border-ring bg-row-selected" : "border-border bg-card"
                            }`}
                          >
                            <div className="flex items-start justify-between gap-2">
                              <button
                                type="button"
                                aria-pressed={isSelected}
                                onClick={() => setSelectedId(s.id)}
                                className="flex min-h-11 cursor-pointer flex-col items-start justify-center text-left"
                              >
                                <span className="font-semibold text-foreground">{s.id}</span>
                                <span className="font-mono text-[13px] text-muted-foreground">
                                  {formatScopedHandle(s)}
                                </span>
                              </button>
                              <PhaseBadge phase={vp} />
                            </div>
                            <dl className="grid gap-1 text-xs">
                              <div className="flex justify-between gap-2">
                                <dt className="text-muted-foreground">Profile</dt>
                                <dd className="font-mono">{s.profile}</dd>
                              </div>
                              <div className="flex justify-between gap-2">
                                <dt className="text-muted-foreground">Repository</dt>
                                <dd className="truncate font-mono">{s.repoDisplay}</dd>
                              </div>
                              <div className="flex justify-between gap-2">
                                <dt className="text-muted-foreground">Auto-Deletes</dt>
                                <dd className={`font-mono tabular-nums ${s.expiresUrgent ? "font-semibold text-status-failed" : ""}`}>
                                  {s.expiresIn}
                                </dd>
                              </div>
                            </dl>
                            <div className="flex flex-wrap gap-2 pt-1">
                              {vp === "ready" ? (
                                <>
                                  <button
                                    type="button"
                                    onClick={() => navigate({ view: "chat", sandboxId: s.id })}
                                    className="inline-flex min-h-11 flex-1 cursor-pointer items-center justify-center rounded-md border border-input bg-card px-3 text-xs font-medium"
                                  >
                                    Chat
                                  </button>
                                  <button
                                    type="button"
                                    onClick={() => navigate({ view: "connect", sandboxId: s.id })}
                                    className="inline-flex min-h-11 flex-1 cursor-pointer items-center justify-center rounded-md border border-input bg-card px-3 text-xs font-medium"
                                  >
                                    Connect
                                  </button>
                                  <button
                                    type="button"
                                    onClick={() => void handleSuspend(s)}
                                    className="inline-flex min-h-11 cursor-pointer items-center justify-center rounded-md border border-input bg-card px-3 text-xs font-medium"
                                  >
                                    Suspend
                                  </button>
                                </>
                              ) : vp === "suspended" ? (
                                <button
                                  type="button"
                                  onClick={() => void handleResume(s)}
                                  className="inline-flex min-h-11 flex-1 cursor-pointer items-center justify-center rounded-md border border-input bg-card px-3 text-xs font-medium"
                                >
                                  Resume
                                </button>
                              ) : (
                                <button
                                  type="button"
                                  onClick={() => setSelectedId(s.id)}
                                  className="inline-flex min-h-11 flex-1 cursor-pointer items-center justify-center rounded-md border border-input bg-card px-3 text-xs font-medium"
                                >
                                  Why?
                                </button>
                              )}
                              {vp !== "terminating" ? (
                                <button
                                  type="button"
                                  onClick={() => setDeletingSandbox(s)}
                                  aria-label={`Delete sandbox ${s.id}`}
                                  className="inline-flex min-h-11 min-w-11 cursor-pointer items-center justify-center rounded-md border border-status-failed text-status-failed"
                                >
                                  <Trash2 className="h-4 w-4" aria-hidden="true" />
                                </button>
                              ) : null}
                            </div>
                          </article>
                        );
                      })
                    )}
                  </div>

                  {/* Desktop Semantic Data Table (>= 1024px) */}
                  <div className="hidden overflow-x-auto rounded-md border border-border lg:block">
                    <table className="w-full border-collapse text-left">
                      <caption className="sr-only">
                        User sandboxes with profile, lifecycle phase, repository, auto-deletion countdown, and actions
                      </caption>
                      <thead>
                        <tr className="border-b border-border bg-muted text-xs font-medium text-muted-foreground">
                          <th scope="col" className="px-2.5 py-2">Sandbox</th>
                          <th scope="col" className="px-2.5 py-2">Profile</th>
                          <th scope="col" className="px-2.5 py-2">Phase</th>
                          <th scope="col" className="px-2.5 py-2">Repository</th>
                          <th scope="col" className="px-2.5 py-2">Auto-Deletes</th>
                          <th scope="col" className="px-2.5 py-2">Actions</th>
                        </tr>
                      </thead>
                      <tbody>
                        {isLoading ? (
                          [0, 1, 2].map((i) => (
                            <tr key={`skel-${i}`} className="h-14 border-t border-border first:border-t-0" aria-busy="true">
                              <td colSpan={6} className="px-2.5 py-3">
                                <div className="grid grid-cols-4 gap-3" role="status">
                                  <span className="sr-only">Loading sandboxes</span>
                                  <div className="h-3 rounded bg-muted" aria-hidden="true" />
                                  <div className="h-3 rounded bg-muted" aria-hidden="true" />
                                  <div className="h-3 rounded bg-muted" aria-hidden="true" />
                                  <div className="h-3 rounded bg-muted" aria-hidden="true" />
                                </div>
                              </td>
                            </tr>
                          ))
                        ) : filteredSandboxes.length === 0 ? (
                          <tr>
                            <td colSpan={6} className="p-6 text-center">
                              {isStaleError && sandboxes.length === 0 ? (
                                <>
                                  <p className="text-xs font-medium text-status-failed">
                                    Unable to load live sandboxes
                                  </p>
                                  <p className="mt-1 text-xs text-muted-foreground">
                                    {sandboxesError instanceof Error
                                      ? sandboxesError.message
                                      : "Control plane request failed."}
                                  </p>
                                  <button
                                    type="button"
                                    onClick={() => void refetch()}
                                    className="mt-2 inline-flex h-7 cursor-pointer items-center rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
                                  >
                                    Retry
                                  </button>
                                </>
                              ) : (
                                <>
                                  <p className="text-xs font-medium text-foreground">
                                    No sandboxes match your filter
                                  </p>
                                  <button
                                    type="button"
                                    onClick={() => {
                                      setPhaseFilter("all");
                                      setQuery("");
                                    }}
                                    className="mt-2 inline-flex h-7 cursor-pointer items-center rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
                                  >
                                    Clear Filters
                                  </button>
                                </>
                              )}
                            </td>
                          </tr>
                        ) : (
                          filteredSandboxes.map((s) => {
                            const vp = normalizeKennelPhase(s.rawPhase, s.deletionTimestamp);
                            const isSelected = selectedId === s.id;
                            return (
                              <tr
                                key={s.id}
                                data-selected={isSelected}
                                className={`h-14 border-t border-border first:border-t-0 ${
                                  isSelected
                                    ? "bg-row-selected shadow-[inset_0_1px_0_var(--af-ring),inset_0_-1px_0_var(--af-ring)]"
                                    : "hover:bg-muted"
                                }`}
                              >
                                <th scope="row" className="px-2.5 py-2 font-normal">
                                  <button
                                    type="button"
                                    aria-pressed={isSelected}
                                    aria-controls="sandboxInspector"
                                    onClick={() => {
                                      setSelectedId(s.id);
                                      setSidebarExpanded(false);
                                    }}
                                    className="flex cursor-pointer flex-col items-start text-left"
                                  >
                                    <span className="font-semibold text-foreground hover:text-link">
                                      {s.id}
                                    </span>
                                    <span className="font-mono text-[13px] text-muted-foreground">
                                      {formatScopedHandle(s)}
                                    </span>
                                  </button>
                                </th>
                                <td className="whitespace-nowrap px-2.5 py-2 font-mono text-[13px]">
                                  {s.profile}
                                </td>
                                <td className="whitespace-nowrap px-2.5 py-2">
                                  <PhaseBadge phase={vp} />
                                </td>
                                <td className="max-w-[150px] truncate px-2.5 py-2 font-mono text-[13px]">
                                  {s.repoDisplay}
                                </td>
                                <td className="whitespace-nowrap px-2.5 py-2 font-mono text-[13px] tabular-nums">
                                  {s.expiresUrgent ? (
                                    <span className="inline-flex items-center gap-1 font-semibold text-status-failed">
                                      <Clock className="h-3.5 w-3.5" aria-hidden="true" />
                                      {s.expiresIn}
                                    </span>
                                  ) : (
                                    s.expiresIn
                                  )}
                                </td>
                                <td className="whitespace-nowrap px-2.5 py-2">
                                  <div className="inline-flex items-center gap-1">
                                    {vp === "ready" ? (
                                      <>
                                        <button
                                          type="button"
                                          onClick={() => navigate({ view: "chat", sandboxId: s.id })}
                                          aria-label={`Open OpenUI chat for ${s.id}`}
                                          className="inline-flex h-7 cursor-pointer items-center rounded-md border border-input bg-card px-2 text-xs font-medium text-foreground hover:bg-muted"
                                        >
                                          Chat
                                        </button>
                                        <button
                                          type="button"
                                          onClick={() => navigate({ view: "connect", sandboxId: s.id })}
                                          aria-label={`Connect clients to ${s.id}`}
                                          className="inline-flex h-7 cursor-pointer items-center rounded-md border border-input bg-card px-2 text-xs font-medium text-foreground hover:bg-muted"
                                        >
                                          Connect
                                        </button>
                                        <button
                                          type="button"
                                          onClick={() => void handleSuspend(s)}
                                          aria-label={`Suspend ${s.id}`}
                                          title={`Suspend ${s.id}`}
                                          className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
                                        >
                                          <Pause className="h-3.5 w-3.5" aria-hidden="true" />
                                        </button>
                                      </>
                                    ) : vp === "suspended" ? (
                                      <button
                                        type="button"
                                        onClick={() => void handleResume(s)}
                                        aria-label={`Resume ${s.id}`}
                                        className="inline-flex h-7 cursor-pointer items-center rounded-md border border-input bg-card px-2 text-xs font-medium text-foreground hover:bg-muted"
                                      >
                                        Resume
                                      </button>
                                    ) : (
                                      <button
                                        type="button"
                                        onClick={() => {
                                          setSelectedId(s.id);
                                          setSidebarExpanded(false);
                                        }}
                                        aria-label={`Diagnose why ${s.id} is ${vp}`}
                                        className="inline-flex h-7 cursor-pointer items-center rounded-md border border-input bg-card px-2 text-xs font-medium text-foreground hover:bg-muted"
                                      >
                                        Why?
                                      </button>
                                    )}
                                    {vp !== "terminating" ? (
                                      <button
                                        type="button"
                                        onClick={() => setDeletingSandbox(s)}
                                        aria-label={`Delete sandbox ${s.id}`}
                                        title={`Delete ${s.id}`}
                                        className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-muted-foreground hover:bg-status-failed-bg hover:text-status-failed"
                                      >
                                        <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                                      </button>
                                    ) : null}
                                  </div>
                                </td>
                              </tr>
                            );
                          })
                        )}
                      </tbody>
                    </table>
                  </div>

                  <p className="text-xs text-muted-foreground">
                    Auto-delete removes the sandbox and workspace PVC at shutdownTime unless deletionPolicy is Retain.
                  </p>
                </section>

                {selectedSandbox ? (
                  <WhyInspector
                    sandbox={selectedSandbox}
                    onClose={() => {
                      setSelectedId(null);
                      setSidebarExpanded(true);
                    }}
                    onRemediate={(filter) => {
                      setQuery("");
                      setPhaseFilter(filter);
                      notify(
                        filter === "idle"
                          ? "Filtered to idle and terminating sandboxes"
                          : `Filtered to ${filter} sandboxes`
                      );
                    }}
                    onNotify={notify}
                  />
                ) : null}
              </>
            )}
          </Suspense>
        </main>
      </div>

      {/* Mobile 4-Tab Bottom Navigation Bar (< 768px, >= 44px touch targets) */}
      <nav
        aria-label="Mobile navigation"
        className="fixed inset-x-0 bottom-0 z-30 grid h-14 grid-cols-4 border-t border-border bg-card md:hidden"
      >
        {(
          [
            {
              id: "sandboxes",
              label: "Sandboxes",
              Icon: LayoutGrid,
              active: route.view === "sandboxes" || route.view === "new",
              go: () => navigate({ view: "sandboxes" }),
            },
            {
              id: "chat",
              label: "Chat",
              Icon: MessageSquare,
              active: route.view === "chat" || route.view === "connect",
              go: () => navigate({ view: "chat", sandboxId: activeWorkspaceSandbox?.id }),
            },
            {
              id: "keys",
              label: "Keys",
              Icon: KeyRound,
              active: route.view === "keys",
              go: () => navigate({ view: "keys" }),
            },
            {
              id: "settings",
              label: "More",
              Icon: Settings,
              active: route.view === "settings" || route.view === "onboarding",
              go: () => navigate({ view: "settings" }),
            },
          ] as const
        ).map((tab) => (
          <button
            key={tab.id}
            type="button"
            onClick={tab.go}
            aria-current={tab.active ? "page" : undefined}
            className={`flex min-h-11 cursor-pointer flex-col items-center justify-center gap-0.5 text-xs font-medium ${
              tab.active ? "text-link" : "text-muted-foreground"
            }`}
          >
            <tab.Icon className="h-4 w-4" aria-hidden="true" />
            <span>{tab.label}</span>
          </button>
        ))}
      </nav>
    </div>
  );
}
