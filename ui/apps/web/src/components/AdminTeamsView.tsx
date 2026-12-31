import {
  INITIAL_ADMIN_TEAMS,
  INITIAL_ADMIN_USERS,
  SessionExpiredError,
  type AdminUserSummary,
  type ForceDeleteUserResponse,
  type TeamSummary,
} from "@agent-farm/core";
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  Clock,
  Copy,
  Monitor,
  Pencil,
  Shield,
  ShieldAlert,
  Trash2,
  Users,
  X,
} from "lucide-react";
import { useEffect, useRef, useState } from "react";
import {
  controlPlaneClient,
  useAdminTeamsQuery,
  useAdminUsersQuery,
} from "../hooks/useControlPlane.ts";

interface AdminTeamsViewProps {
  dataMode?: "live" | "demo";
  isAdmin: boolean;
  isAdminLoading?: boolean;
  onSessionExpired?: () => void;
  onOpenSandbox?: (namespace: string, sandboxId: string) => void;
  onNotify: (message: string, tone?: "info" | "error") => void;
}

function formatDuration(seconds: number): string {
  if (seconds <= 0) return "0s";
  const mins = Math.floor(seconds / 60);
  const secs = seconds % 60;
  if (mins === 0) return `${secs}s`;
  return `${mins}m ${secs}s`;
}

function isUserTerminating(user: AdminUserSummary): boolean {
  if (user.terminatingSeconds > 0) return true;
  return Boolean(
    user.conditions?.some(
      (c) => c.type === "NamespaceTerminating" && c.status === "True"
    )
  );
}

export function AdminTeamsView({
  dataMode = "demo",
  isAdmin,
  isAdminLoading = false,
  onSessionExpired,
  onOpenSandbox,
  onNotify,
}: AdminTeamsViewProps) {
  const canQueryLive = dataMode === "live" && isAdmin;

  const [localTeams, setLocalTeams] = useState<TeamSummary[]>(INITIAL_ADMIN_TEAMS);
  const [localUsers, setLocalUsers] = useState<AdminUserSummary[]>(INITIAL_ADMIN_USERS);

  const {
    teams: liveTeams,
    isLoading: loadingTeams,
    error: teamsError,
    refetch: refetchTeams,
  } = useAdminTeamsQuery(canQueryLive, onSessionExpired);
  const {
    users: liveUsers,
    isLoading: loadingUsers,
    error: usersError,
    refetch: refetchUsers,
  } = useAdminUsersQuery(canQueryLive, onSessionExpired);

  const teams = dataMode === "live" ? (liveTeams ?? []) : localTeams;
  const users = dataMode === "live" ? (liveUsers ?? []) : localUsers;

  const [activeTab, setActiveTab] = useState<"teams" | "users">("teams");
  const [copiedNS, setCopiedNS] = useState<string | null>(null);

  // Team Edit Drawer state
  const [editingTeam, setEditingTeam] = useState<TeamSummary | null>(null);
  const [membersText, setMembersText] = useState("");
  const [leadGroupsText, setLeadGroupsText] = useState("");
  const [budgetNotesText, setBudgetNotesText] = useState("");
  const [teamFormError, setTeamFormError] = useState<string | null>(null);
  const [savingTeam, setSavingTeam] = useState(false);
  const teamErrorRef = useRef<HTMLDivElement | null>(null);

  // NamespaceTerminating Triage Drawer state
  const [triageUser, setTriageUser] = useState<AdminUserSummary | null>(null);
  const [inspectedNamespaces, setInspectedNamespaces] = useState<Record<string, boolean>>({});

  // Delete User Dialog state
  const [deletingUser, setDeletingUser] = useState<AdminUserSummary | null>(null);
  const [deleteTyped, setDeleteTyped] = useState("");
  const [deleteDryRunResources, setDeleteDryRunResources] = useState<string[] | null>(null);
  const [deleteDryRunLoading, setDeleteDryRunLoading] = useState(false);
  const [deleteDryRunError, setDeleteDryRunError] = useState<string | null>(null);
  const [deletingInFlight, setDeletingInFlight] = useState(false);

  // Force-Delete User Dialog state
  const [forceUser, setForceUser] = useState<AdminUserSummary | null>(null);
  const [forceTyped, setForceTyped] = useState("");
  const [forceAckOrphans, setForceAckOrphans] = useState(false);
  const [forceInspected, setForceInspected] = useState(false);
  const [forceInFlight, setForceInFlight] = useState(false);
  const [forceError, setForceError] = useState<string | null>(null);
  const [forceResult, setForceResult] = useState<ForceDeleteUserResponse | null>(null);

  useEffect(() => {
    if (!deletingUser) return;
    setDeleteTyped("");
    setDeleteDryRunError(null);
    if (dataMode !== "live") {
      setDeleteDryRunResources([
        `User ${deletingUser.name}`,
        `Namespace ${deletingUser.namespace}`,
        ...(deletingUser.blockingKennels ?? []).map(
          (k) => `Kennel ${deletingUser.namespace}/${k}`
        ),
      ]);
      setDeleteDryRunLoading(false);
      return;
    }

    let cancelled = false;
    setDeleteDryRunLoading(true);
    setDeleteDryRunResources(null);
    controlPlaneClient
      .deleteAdminUser(deletingUser.namespace, { dryRun: true })
      .then((res) => {
        if (!cancelled) {
          setDeleteDryRunResources(res.impactedResources ?? []);
        }
      })
      .catch((err: unknown) => {
        if (cancelled) return;
        if (err instanceof SessionExpiredError) {
          onSessionExpired?.();
        } else {
          setDeleteDryRunError(
            err instanceof Error ? err.message : "Failed to load dry-run impact preview."
          );
        }
      })
      .finally(() => {
        if (!cancelled) setDeleteDryRunLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [deletingUser, dataMode, onSessionExpired]);

  // Avoid flashing Access Denied before current-user admin check settles on direct loads.
  if (dataMode === "live" && isAdminLoading) {
    return (
      <section
        aria-label="Checking administrator permissions"
        role="status"
        aria-busy="true"
        className="flex flex-1 flex-col gap-4 bg-card p-6"
      >
        <span className="sr-only">Checking administrator permissions</span>
        <div className="h-6 w-56 rounded bg-muted" aria-hidden="true" />
        <div className="h-24 w-full rounded bg-muted" aria-hidden="true" />
        <div className="h-24 w-full rounded bg-muted" aria-hidden="true" />
      </section>
    );
  }

  // Strict Admin-Only Guard in live mode (fail closed)
  if (dataMode === "live" && !isAdmin) {
    return (
      <section
        aria-label="Access Denied"
        className="flex flex-1 flex-col items-center justify-center gap-3 bg-card p-8 text-center"
      >
        <div className="flex h-12 w-12 items-center justify-center rounded-full border border-status-failed-border bg-status-failed-bg text-status-failed">
          <ShieldAlert className="h-6 w-6" aria-hidden="true" />
        </div>
        <h1 className="text-xl font-semibold tracking-tight text-foreground">
          Platform Admin Access Required
        </h1>
        <p className="max-w-md text-xs leading-relaxed text-muted-foreground">
          The <code>/admin/teams</code> console is restricted to platform administrators configured via <code>--admin-groups</code>. Standard developers and read-only Team Leads do not have access to <code>/v1/admin/*</code>.
        </p>
      </section>
    );
  }

  const handleCopyNamespace = async (ns: string) => {
    try {
      await navigator.clipboard.writeText(ns);
      setCopiedNS(ns);
      onNotify(`Copied namespace ${ns}`);
      window.setTimeout(() => setCopiedNS((prev) => (prev === ns ? null : prev)), 1500);
    } catch {
      onNotify("Clipboard unavailable; select and copy the namespace manually", "error");
    }
  };

  const openEditTeam = (team: TeamSummary) => {
    setEditingTeam(team);
    setMembersText(team.members.join("\n"));
    setLeadGroupsText(team.leadGroups.join(", "));
    setBudgetNotesText(team.budgetNotes ?? "");
    setTeamFormError(null);
  };

  const handleSaveTeam = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!editingTeam || savingTeam) return;

    const members = membersText
      .split(/[\n,]/)
      .map((s) => s.trim())
      .filter(Boolean);
    const leadGroups = leadGroupsText
      .split(/[\n,]/)
      .map((s) => s.trim())
      .filter(Boolean);
    const budgetNotes = budgetNotesText.trim();

    if (budgetNotes.length > 1024) {
      setTeamFormError("Budget notes must be 1024 characters or fewer.");
      window.setTimeout(() => teamErrorRef.current?.focus(), 0);
      return;
    }

    setTeamFormError(null);
    if (dataMode === "live") {
      setSavingTeam(true);
      try {
        await controlPlaneClient.updateAdminTeam(editingTeam.name, {
          members,
          leadGroups,
          budgetNotes,
        });
        onNotify(`Updated team "${editingTeam.name}" ConfigMap`);
        setEditingTeam(null);
        void refetchTeams();
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          onSessionExpired?.();
        } else {
          setTeamFormError(
            err instanceof Error ? err.message : "Failed to update team."
          );
          window.setTimeout(() => teamErrorRef.current?.focus(), 0);
        }
      } finally {
        setSavingTeam(false);
      }
      return;
    }

    setLocalTeams((prev) =>
      prev.map((t) =>
        t.name === editingTeam.name
          ? {
              ...t,
              members,
              leadGroups,
              budgetNotes,
              updatedAt: new Date().toISOString(),
            }
          : t
      )
    );
    onNotify(`Updated team "${editingTeam.name}"`);
    setEditingTeam(null);
  };

  const handleConfirmDeleteUser = async () => {
    if (!deletingUser || deletingInFlight) return;
    if (dataMode === "live") {
      setDeletingInFlight(true);
      try {
        await controlPlaneClient.deleteAdminUser(deletingUser.namespace, {
          dryRun: false,
        });
        onNotify(
          `Initiated deletion of User ${deletingUser.email} (${deletingUser.namespace})`
        );
        setDeletingUser(null);
        void refetchUsers();
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          onSessionExpired?.();
        } else {
          setDeleteDryRunError(
            err instanceof Error ? err.message : "Failed to delete user."
          );
        }
      } finally {
        setDeletingInFlight(false);
      }
      return;
    }

    setLocalUsers((prev) =>
      prev.map((u) =>
        u.namespace === deletingUser.namespace
          ? {
              ...u,
              terminatingSeconds: 5,
              conditions: [
                {
                  type: "NamespaceReady",
                  status: "False",
                  reason: "Terminating",
                  lastTransitionTime: new Date().toISOString(),
                },
                {
                  type: "NamespaceTerminating",
                  status: "True",
                  reason: "Deleting",
                  lastTransitionTime: new Date().toISOString(),
                },
                {
                  type: "Ready",
                  status: "False",
                  reason: "Terminating",
                  lastTransitionTime: new Date().toISOString(),
                },
              ],
            }
          : u
      )
    );
    onNotify(`User ${deletingUser.email} transitioned to NamespaceTerminating`);
    setDeletingUser(null);
  };

  const openForceDeleteDialog = (user: AdminUserSummary, alreadyInspected = false) => {
    setForceUser(user);
    setForceTyped("");
    setForceAckOrphans(false);
    setForceInspected(alreadyInspected || Boolean(inspectedNamespaces[user.namespace]));
    setForceError(null);
    setForceResult(null);
  };

  const handleExecuteForceDelete = async () => {
    if (!forceUser || forceInFlight) return;
    setForceError(null);

    if (dataMode === "live") {
      setForceInFlight(true);
      try {
        const res = await controlPlaneClient.forceDeleteAdminUser(
          forceUser.namespace,
          forceAckOrphans
        );
        setForceResult(res);
        onNotify(
          `Force-delete initiated for ${forceUser.namespace} (audit ${res.auditEventRef})`
        );
        void refetchUsers();
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          onSessionExpired?.();
        } else {
          setForceError(
            err instanceof Error ? err.message : "Force-delete failed."
          );
        }
      } finally {
        setForceInFlight(false);
      }
      return;
    }

    const hash = forceUser.namespace.replace(/^u-/, "");
    const demoResult: ForceDeleteUserResponse = {
      status: "force-deleting",
      namespace: forceUser.namespace,
      orphanedResources: [
        `Namespace ${forceUser.namespace} (verify orphan sweeper cleanup)`,
        ...(forceUser.blockingKennels ?? []).flatMap((k) => [
          `Kennel ${forceUser.namespace}/${k}`,
          `ConfigMap llm/${hash}-${k}-gateway-key`,
        ]),
      ],
      auditEventRef: `agent-sandbox-system/force-delete-${forceUser.namespace.slice(0, 12)}-${Date.now()}`,
    };
    setForceResult(demoResult);
    setLocalUsers((prev) => prev.filter((u) => u.namespace !== forceUser.namespace));
    onNotify(`Force-delete recorded for ${forceUser.namespace}`);
  };

  const deleteMatches = deletingUser
    ? deleteTyped.trim() === deletingUser.email ||
      deleteTyped.trim() === deletingUser.namespace
    : false;
  const forceMatches = forceUser
    ? forceTyped.trim() === forceUser.email ||
      forceTyped.trim() === forceUser.namespace
    : false;

  const liveError =
    activeTab === "teams"
      ? teamsError && !(teamsError instanceof SessionExpiredError)
        ? teamsError
        : null
      : usersError && !(usersError instanceof SessionExpiredError)
        ? usersError
        : null;

  return (
    <section
      aria-label="Teams and Users Administration"
      className="relative flex flex-1 flex-col gap-5 bg-card p-4 lg:p-6"
    >
      {/* Desktop Web Only Notice on narrow mobile screens (< 768px) */}
      <div
        role="note"
        className="flex items-start gap-2.5 rounded-md border border-status-provisioning-border bg-status-provisioning-bg p-3 text-xs text-status-provisioning md:hidden"
      >
        <Monitor className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
        <div>
          <strong>Desktop Web Only:</strong> Teams &amp; Users administration and audited Force-Delete workflows are designed for desktop viewports (≥768px). Open this screen on a desktop browser for full table and triage controls.
        </div>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border pb-4">
        <div>
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-xl font-semibold tracking-tight text-foreground">
              Teams &amp; Users
            </h1>
            <span className="inline-flex h-6 items-center gap-1 rounded-full border border-status-provisioning-border bg-status-provisioning-bg px-2.5 text-xs font-medium text-status-provisioning">
              <Shield className="h-3.5 w-3.5" aria-hidden="true" />
              {dataMode === "live" ? "Platform Admin" : "Admin Preview"}
            </span>
          </div>
          <p className="mt-0.5 text-xs text-muted-foreground">
            Manage Team ConfigMaps in <code>agent-sandbox-system</code> and cluster-scoped <code>User</code> CRs. Team Leads receive strictly <strong>read-only</strong> (<code>get</code>/<code>list</code>/<code>watch</code>) RBAC on member Kennels &amp; pod logs.
          </p>
        </div>

        <div
          role="tablist"
          aria-label="Admin section"
          className="inline-flex rounded-md border border-border bg-muted p-0.5"
        >
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "teams"}
            onClick={() => setActiveTab("teams")}
            className={`inline-flex h-8 cursor-pointer items-center gap-1.5 rounded px-3 text-xs font-medium ${
              activeTab === "teams"
                ? "bg-card text-foreground shadow-[inset_0_0_0_1px_var(--af-border)]"
                : "text-muted-foreground hover:text-foreground"
            }`}
          >
            <Users className="h-3.5 w-3.5" aria-hidden="true" />
            <span>Teams</span>
            <span className="font-mono tabular-nums opacity-80">{teams.length}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "users"}
            onClick={() => setActiveTab("users")}
            className={`inline-flex h-8 cursor-pointer items-center gap-1.5 rounded px-3 text-xs font-medium ${
              activeTab === "users"
                ? "bg-card text-foreground shadow-[inset_0_0_0_1px_var(--af-border)]"
                : "text-muted-foreground hover:text-foreground"
            }`}
          >
            <Shield className="h-3.5 w-3.5" aria-hidden="true" />
            <span>Users &amp; Namespaces</span>
            <span className="font-mono tabular-nums opacity-80">{users.length}</span>
          </button>
        </div>
      </div>

      {liveError ? (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-status-failed-border bg-status-failed-bg px-3 py-2.5 text-xs text-status-failed"
        >
          <span className="inline-flex items-center gap-1.5 font-medium">
            <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
            <span>
              {liveError instanceof Error
                ? liveError.message
                : "Failed to load admin resources."}
            </span>
          </span>
          <button
            type="button"
            onClick={() =>
              void (activeTab === "teams" ? refetchTeams() : refetchUsers())
            }
            className="h-7 cursor-pointer rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
          >
            Retry
          </button>
        </div>
      ) : null}

      {/* Tab 1: Teams */}
      {activeTab === "teams" ? (
        <div className="hidden overflow-x-auto rounded-md border border-border md:block">
          <table className="w-full border-collapse text-left">
            <caption className="sr-only">
              Teams in agent-sandbox-system with read-only lead groups, member counts, budget notes, and edit actions
            </caption>
            <thead>
              <tr className="border-b border-border bg-muted text-xs font-medium text-muted-foreground">
                <th scope="col" className="px-3 py-2">Team</th>
                <th scope="col" className="px-3 py-2">Lead Groups (Read-Only RBAC)</th>
                <th scope="col" className="px-3 py-2">Members</th>
                <th scope="col" className="px-3 py-2">Budget / Quota Notes</th>
                <th scope="col" className="px-3 py-2">Actions</th>
              </tr>
            </thead>
            <tbody>
              {loadingTeams ? (
                [0, 1].map((i) => (
                  <tr key={`t-skel-${i}`} className="h-14 border-t border-border first:border-t-0" aria-busy="true">
                    <td colSpan={5} className="px-3 py-3">
                      <div className="h-3 w-full rounded bg-muted" role="status">
                        <span className="sr-only">Loading teams</span>
                      </div>
                    </td>
                  </tr>
                ))
              ) : teams.length === 0 ? (
                <tr>
                  <td colSpan={5} className="p-8 text-center text-xs text-muted-foreground">
                    No Team ConfigMaps labeled <code>agentfarm.dev/resource=team</code> found in <code>agent-sandbox-system</code>.
                  </td>
                </tr>
              ) : (
                teams.map((team) => (
                  <tr
                    key={team.name}
                    className="h-14 border-t border-border first:border-t-0 hover:bg-muted"
                  >
                    <th scope="row" className="whitespace-nowrap px-3 py-2 font-mono text-[13px] font-semibold text-foreground">
                      {team.name}
                    </th>
                    <td className="px-3 py-2">
                      <div className="flex flex-wrap gap-1">
                        {team.leadGroups.length === 0 ? (
                          <span className="text-xs text-muted-foreground">—</span>
                        ) : (
                          team.leadGroups.map((g) => (
                            <span
                              key={g}
                              className="inline-flex rounded-full border border-border bg-surface-chrome px-2 py-0.5 font-mono text-xs text-foreground"
                            >
                              {g}
                            </span>
                          ))
                        )}
                      </div>
                    </td>
                    <td className="whitespace-nowrap px-3 py-2 font-mono text-[13px] tabular-nums text-foreground">
                      {team.members.length}
                    </td>
                    <td className="max-w-xs truncate px-3 py-2 text-xs text-muted-foreground">
                      {team.budgetNotes || "—"}
                    </td>
                    <td className="whitespace-nowrap px-3 py-2">
                      <button
                        type="button"
                        onClick={() => openEditTeam(team)}
                        className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
                      >
                        <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
                        <span>Edit Team</span>
                      </button>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      ) : (
        /* Tab 2: Users & Namespaces */
        <div className="hidden overflow-x-auto rounded-md border border-border md:block">
          <table className="w-full border-collapse text-left">
            <caption className="sr-only">
              Cluster-scoped User CRs with email, team, namespace, lifecycle conditions, sandbox counts, and administrative actions
            </caption>
            <thead>
              <tr className="border-b border-border bg-muted text-xs font-medium text-muted-foreground">
                <th scope="col" className="px-3 py-2">User</th>
                <th scope="col" className="px-3 py-2">Team</th>
                <th scope="col" className="px-3 py-2">Namespace</th>
                <th scope="col" className="px-3 py-2">Conditions</th>
                <th scope="col" className="px-3 py-2">Sandboxes</th>
                <th scope="col" className="px-3 py-2">Actions</th>
              </tr>
            </thead>
            <tbody>
              {loadingUsers ? (
                [0, 1].map((i) => (
                  <tr key={`u-skel-${i}`} className="h-14 border-t border-border first:border-t-0" aria-busy="true">
                    <td colSpan={6} className="px-3 py-3">
                      <div className="h-3 w-full rounded bg-muted" role="status">
                        <span className="sr-only">Loading users</span>
                      </div>
                    </td>
                  </tr>
                ))
              ) : users.length === 0 ? (
                <tr>
                  <td colSpan={6} className="p-8 text-center text-xs text-muted-foreground">
                    No cluster-scoped User CRs found.
                  </td>
                </tr>
              ) : (
                users.map((u) => {
                  const terminating = isUserTerminating(u);
                  const readyCond = u.conditions?.find((c) => c.type === "Ready");
                  const isReady = readyCond?.status === "True" && !terminating;
                  return (
                    <tr
                      key={u.namespace}
                      className="h-14 border-t border-border first:border-t-0 hover:bg-muted"
                    >
                      <th scope="row" className="px-3 py-2 font-normal">
                        <div className="flex flex-col">
                          <span className="text-sm font-semibold text-foreground">
                            {u.email}
                          </span>
                          {u.displayName ? (
                            <span className="text-xs text-muted-foreground">
                              {u.displayName}
                            </span>
                          ) : null}
                        </div>
                      </th>
                      <td className="whitespace-nowrap px-3 py-2 font-mono text-[13px] text-foreground">
                        {u.team || "—"}
                      </td>
                      <td className="whitespace-nowrap px-3 py-2">
                        <div className="inline-flex items-center gap-1.5 font-mono text-[13px] text-foreground">
                          <span className="max-w-[160px] truncate">{u.namespace}</span>
                          <button
                            type="button"
                            onClick={() => void handleCopyNamespace(u.namespace)}
                            aria-label={`Copy namespace ${u.namespace}`}
                            className="inline-flex h-6 w-6 cursor-pointer items-center justify-center rounded text-muted-foreground hover:bg-surface-chrome hover:text-foreground"
                          >
                            {copiedNS === u.namespace ? (
                              <Check className="h-3.5 w-3.5 text-status-ready" aria-hidden="true" />
                            ) : (
                              <Copy className="h-3.5 w-3.5" aria-hidden="true" />
                            )}
                          </button>
                        </div>
                      </td>
                      <td className="whitespace-nowrap px-3 py-2">
                        {terminating ? (
                          <span className="inline-flex items-center gap-1 rounded-full border border-status-terminating-border bg-status-terminating-bg px-2 py-0.5 text-xs font-medium tabular-nums text-status-terminating">
                            <Clock className="h-3.5 w-3.5" aria-hidden="true" />
                            <span>
                              NamespaceTerminating ({formatDuration(u.terminatingSeconds)})
                            </span>
                          </span>
                        ) : isReady ? (
                          <span className="inline-flex items-center gap-1 rounded-full border border-status-ready-border bg-status-ready-bg px-2 py-0.5 text-xs font-medium text-status-ready">
                            <CheckCircle2 className="h-3.5 w-3.5" aria-hidden="true" />
                            <span>Ready</span>
                          </span>
                        ) : (
                          <span className="inline-flex items-center gap-1 rounded-full border border-status-provisioning-border bg-status-provisioning-bg px-2 py-0.5 text-xs font-medium text-status-provisioning">
                            <AlertTriangle className="h-3.5 w-3.5" aria-hidden="true" />
                            <span>{readyCond?.reason || "Pending"}</span>
                          </span>
                        )}
                      </td>
                      <td className="whitespace-nowrap px-3 py-2 font-mono text-xs tabular-nums text-foreground">
                        {u.activeSandboxes} active
                        {u.terminatingSandboxes > 0 ? (
                          <span className="ml-1 text-status-terminating">
                            · {u.terminatingSandboxes} term
                          </span>
                        ) : null}
                      </td>
                      <td className="whitespace-nowrap px-3 py-2">
                        <div className="inline-flex items-center gap-1.5">
                          {terminating ? (
                            <button
                              type="button"
                              onClick={() => {
                                setTriageUser(u);
                                setInspectedNamespaces((prev) => ({
                                  ...prev,
                                  [u.namespace]: true,
                                }));
                              }}
                              className="inline-flex h-7 cursor-pointer items-center rounded-md border border-status-terminating-border bg-status-terminating-bg px-2.5 text-xs font-medium text-status-terminating hover:opacity-90"
                            >
                              Triage Blockers
                            </button>
                          ) : null}
                          {onOpenSandbox && u.blockingKennels && u.blockingKennels[0] ? (
                            <button
                              type="button"
                              onClick={() =>
                                onOpenSandbox(u.namespace, u.blockingKennels![0])
                              }
                              className="inline-flex h-7 cursor-pointer items-center rounded-md border border-input bg-card px-2 text-xs font-medium text-foreground hover:bg-muted"
                            >
                              View Sandbox
                            </button>
                          ) : null}
                          <button
                            type="button"
                            onClick={() => setDeletingUser(u)}
                            className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-input bg-card px-2 text-xs font-medium text-foreground hover:bg-muted"
                          >
                            <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                            <span>Delete</span>
                          </button>
                          <button
                            type="button"
                            onClick={() => openForceDeleteDialog(u)}
                            className="inline-flex h-7 cursor-pointer items-center rounded-md border border-status-failed-border bg-status-failed-bg px-2 text-xs font-medium text-status-failed hover:opacity-90"
                          >
                            Force-Delete
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      )}

      {/* Team Edit Slide-over Drawer (420px) */}
      {editingTeam ? (
        <div
          className="fixed inset-0 z-50 flex justify-end bg-[#090D16]/45"
          role="dialog"
          aria-modal="true"
          aria-labelledby="edit-team-drawer-title"
        >
          <div className="flex h-full w-full max-w-[420px] flex-col border-l border-border bg-card shadow-modal">
            <div className="flex items-start justify-between gap-2 border-b border-border p-4">
              <div>
                <h2 id="edit-team-drawer-title" className="text-[15px] font-semibold text-foreground">
                  Edit Team: <span className="font-mono">{editingTeam.name}</span>
                </h2>
                <p className="mt-0.5 text-xs text-muted-foreground">
                  Updates ConfigMap in <code>agent-sandbox-system</code>; operator reconciles member RoleBindings.
                </p>
              </div>
              <button
                type="button"
                onClick={() => setEditingTeam(null)}
                aria-label="Close team editor"
                className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                <X className="h-4 w-4" aria-hidden="true" />
              </button>
            </div>

            <form
              onSubmit={(e) => void handleSaveTeam(e)}
              noValidate
              className="flex flex-1 flex-col gap-4 overflow-y-auto p-4"
            >
              {teamFormError ? (
                <div
                  ref={teamErrorRef}
                  role="alert"
                  tabIndex={-1}
                  className="rounded-md border border-status-failed-border bg-status-failed-bg px-3 py-2 text-xs text-status-failed"
                >
                  {teamFormError}
                </div>
              ) : null}

              <div className="rounded-md border border-border bg-surface-chrome p-3 text-xs text-muted-foreground">
                <strong className="text-foreground">Read-only Team Lead RBAC:</strong> Groups listed below bind to <code>agentfarm-team-lead</code> (<code>get</code>, <code>list</code>, <code>watch</code> on member Kennels &amp; <code>pods/log</code>) — never Secrets and never Delete Sandbox.
              </div>

              <div className="grid gap-1">
                <label htmlFor="team-lead-groups" className="text-xs font-medium text-foreground">
                  Lead Groups (comma-separated)
                </label>
                <input
                  id="team-lead-groups"
                  type="text"
                  value={leadGroupsText}
                  onChange={(e) => setLeadGroupsText(e.target.value)}
                  placeholder="team-leads:platform"
                  className="h-8 rounded-md border border-input bg-card px-2.5 font-mono text-[13px] text-foreground"
                />
              </div>

              <div className="grid gap-1">
                <label htmlFor="team-members" className="text-xs font-medium text-foreground">
                  Team Members (one email per line or comma-separated)
                </label>
                <textarea
                  id="team-members"
                  rows={6}
                  value={membersText}
                  onChange={(e) => setMembersText(e.target.value)}
                  placeholder="alex@company.com"
                  className="rounded-md border border-input bg-card p-2.5 font-mono text-[13px] text-foreground"
                />
              </div>

              <div className="grid gap-1">
                <label htmlFor="team-budget-notes" className="text-xs font-medium text-foreground">
                  Budget &amp; Quota Notes
                </label>
                <input
                  id="team-budget-notes"
                  type="text"
                  value={budgetNotesText}
                  onChange={(e) => setBudgetNotesText(e.target.value)}
                  placeholder="5 sandboxes/user · 4 CPU / 8Gi cap"
                  className="h-8 rounded-md border border-input bg-card px-2.5 text-sm text-foreground"
                />
              </div>

              <div className="mt-auto flex justify-end gap-2 border-t border-border pt-3">
                <button
                  type="button"
                  onClick={() => setEditingTeam(null)}
                  className="h-8 cursor-pointer rounded-md border border-input bg-card px-3 text-xs font-medium text-foreground hover:bg-muted"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  disabled={savingTeam}
                  className="h-8 cursor-pointer rounded-md bg-primary px-3 text-xs font-medium text-primary-foreground hover:bg-primary-hover disabled:cursor-not-allowed disabled:opacity-60"
                >
                  {savingTeam ? "Saving…" : "Save Team"}
                </button>
              </div>
            </form>
          </div>
        </div>
      ) : null}

      {/* NamespaceTerminating Triage Drawer (420px) */}
      {triageUser ? (
        <div
          className="fixed inset-0 z-50 flex justify-end bg-[#090D16]/45"
          role="dialog"
          aria-modal="true"
          aria-labelledby="triage-drawer-title"
        >
          <div className="flex h-full w-full max-w-[420px] flex-col border-l border-border bg-card shadow-modal">
            <div className="flex items-start justify-between gap-2 border-b border-border p-4">
              <div>
                <h2 id="triage-drawer-title" className="text-[15px] font-semibold text-foreground">
                  NamespaceTerminating Triage
                </h2>
                <p className="mt-0.5 font-mono text-xs text-muted-foreground">
                  {triageUser.email} · {triageUser.namespace}
                </p>
              </div>
              <button
                type="button"
                onClick={() => setTriageUser(null)}
                aria-label="Close triage drawer"
                className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                <X className="h-4 w-4" aria-hidden="true" />
              </button>
            </div>

            <div className="flex flex-1 flex-col gap-4 overflow-y-auto p-4 text-xs">
              <div className="rounded-md border border-status-terminating-border bg-status-terminating-bg p-3 text-status-terminating">
                <div className="flex items-center justify-between gap-2 font-semibold">
                  <span className="inline-flex items-center gap-1.5">
                    <Clock className="h-4 w-4" aria-hidden="true" />
                    <span>namespace_terminating_seconds</span>
                  </span>
                  <span className="font-mono tabular-nums">
                    {triageUser.terminatingSeconds}s ({formatDuration(triageUser.terminatingSeconds)})
                  </span>
                </div>
              </div>

              <div>
                <h3 className="mb-1.5 text-xs font-semibold text-foreground">
                  Blocking Kennels ({triageUser.blockingKennels?.length ?? 0})
                </h3>
                {triageUser.blockingKennels && triageUser.blockingKennels.length > 0 ? (
                  <ul className="list-disc space-y-1 pl-4 font-mono text-[13px] text-foreground">
                    {triageUser.blockingKennels.map((k) => (
                      <li key={k}>{k}</li>
                    ))}
                  </ul>
                ) : (
                  <p className="text-muted-foreground">No remaining Kennels reported.</p>
                )}
              </div>

              <div>
                <h3 className="mb-1.5 text-xs font-semibold text-foreground">
                  Blocking Finalizers ({triageUser.blockingFinalizers?.length ?? 0})
                </h3>
                {triageUser.blockingFinalizers && triageUser.blockingFinalizers.length > 0 ? (
                  <ul className="list-disc space-y-1 pl-4 font-mono text-[13px] text-foreground">
                    {triageUser.blockingFinalizers.map((f) => (
                      <li key={f}>{f}</li>
                    ))}
                  </ul>
                ) : (
                  <p className="text-muted-foreground">No finalizers reported.</p>
                )}
              </div>

              <div className="mt-auto flex justify-end gap-2 border-t border-border pt-3">
                <button
                  type="button"
                  onClick={() => setTriageUser(null)}
                  className="h-8 cursor-pointer rounded-md border border-input bg-card px-3 text-xs font-medium text-foreground hover:bg-muted"
                >
                  Close
                </button>
                <button
                  type="button"
                  onClick={() => {
                    const target = triageUser;
                    setTriageUser(null);
                    openForceDeleteDialog(target, true);
                  }}
                  className="h-8 cursor-pointer rounded-md bg-destructive px-3 text-xs font-medium text-destructive-foreground hover:bg-destructive-hover"
                >
                  Proceed to Force-Delete
                </button>
              </div>
            </div>
          </div>
        </div>
      ) : null}

      {/* Delete User Confirmation Dialog */}
      {deletingUser ? (
        <div
          className="fixed inset-0 z-60 flex items-center justify-center bg-[#090D16]/60 p-4"
          role="dialog"
          aria-modal="true"
          aria-labelledby="delete-user-title"
        >
          <div className="grid w-full max-w-md gap-4 rounded-lg border border-status-failed-border bg-card p-5 shadow-modal">
            <div>
              <h2 id="delete-user-title" className="text-base font-semibold text-foreground">
                Delete User: {deletingUser.email}
              </h2>
              <p className="mt-1 text-xs text-muted-foreground">
                Gracefully deletes the cluster-scoped <code>User</code> CR and transitions namespace <code className="font-mono">{deletingUser.namespace}</code> to <code>NamespaceTerminating</code> after Kennel finalizers drain.
              </p>
            </div>

            {deleteDryRunLoading ? (
              <p className="text-xs text-muted-foreground" role="status">
                Loading dry-run impact preview…
              </p>
            ) : deleteDryRunError ? (
              <p
                role="alert"
                className="rounded-md border border-status-failed-border bg-status-failed-bg px-3 py-2 text-xs text-status-failed"
              >
                {deleteDryRunError}
              </p>
            ) : (
              <ul className="max-h-40 list-disc space-y-1 overflow-y-auto pl-4 font-mono text-xs text-muted-foreground">
                {(deleteDryRunResources ?? []).map((r) => (
                  <li key={r}>{r}</li>
                ))}
              </ul>
            )}

            <div className="grid gap-1">
              <label htmlFor="delete-user-confirm" className="text-xs font-medium text-foreground">
                Type <code className="font-mono">{deletingUser.email}</code> or{" "}
                <code className="font-mono">{deletingUser.namespace}</code> to confirm
              </label>
              <input
                id="delete-user-confirm"
                type="text"
                value={deleteTyped}
                onChange={(e) => setDeleteTyped(e.target.value)}
                placeholder={deletingUser.email}
                autoFocus
                className="h-8 rounded-md border border-input bg-card px-2.5 font-mono text-[13px] text-foreground"
              />
            </div>

            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setDeletingUser(null)}
                className="h-8 cursor-pointer rounded-md border border-input bg-card px-3 text-xs font-medium text-foreground hover:bg-muted"
              >
                Cancel
              </button>
              <button
                type="button"
                disabled={!deleteMatches || deletingInFlight}
                onClick={() => void handleConfirmDeleteUser()}
                className="h-8 cursor-pointer rounded-md bg-destructive px-3 text-xs font-medium text-destructive-foreground hover:bg-destructive-hover disabled:cursor-not-allowed disabled:opacity-50"
              >
                {deletingInFlight ? "Deleting…" : "Delete User"}
              </button>
            </div>
          </div>
        </div>
      ) : null}

      {/* Audited Force-Delete User Dialog (Admin Only) */}
      {forceUser ? (
        <div
          className="fixed inset-0 z-60 flex items-center justify-center bg-[#090D16]/60 p-4"
          role="dialog"
          aria-modal="true"
          aria-labelledby="force-delete-user-title"
        >
          <div className="grid w-full max-w-lg gap-4 rounded-lg border border-status-failed-border bg-card p-5 shadow-modal">
            <div>
              <h2 id="force-delete-user-title" className="text-base font-semibold text-foreground">
                Audited Force-Delete User: {forceUser.email}
              </h2>
              <p className="mt-1 font-mono text-xs text-muted-foreground">
                {forceUser.namespace}
              </p>
            </div>

            {forceResult ? (
              <div className="grid gap-3 text-xs">
                <div className="rounded-md border border-status-provisioning-border bg-status-provisioning-bg p-3 text-status-provisioning">
                  <p className="font-semibold">
                    Force-delete initiated ({forceResult.status})
                  </p>
                  <p className="mt-1 font-mono">
                    Audit Event: {forceResult.auditEventRef}
                  </p>
                </div>
                <div>
                  <h3 className="mb-1 font-semibold text-foreground">
                    Recorded Potentially Orphaned Resources (verify orphan sweeper cleanup):
                  </h3>
                  <ul className="max-h-44 list-disc space-y-1 overflow-y-auto pl-4 font-mono text-muted-foreground">
                    {forceResult.orphanedResources.map((item) => (
                      <li key={item}>{item}</li>
                    ))}
                  </ul>
                </div>
                <div className="flex justify-end">
                  <button
                    type="button"
                    onClick={() => setForceUser(null)}
                    className="h-8 cursor-pointer rounded-md bg-primary px-3 text-xs font-medium text-primary-foreground hover:bg-primary-hover"
                  >
                    Done
                  </button>
                </div>
              </div>
            ) : (
              <>
                <div className="rounded-md border border-status-failed-border bg-status-failed-bg p-3 text-xs text-status-failed">
                  <strong>Finalizer bypass warning:</strong> Force-delete annotates blocking Kennels and the User CR with <code>agentfarm.dev/force: &quot;true&quot;</code>, bypassing normal cleanup finalizers and emitting an audit Event for orphan-sweeper verification.
                </div>

                {/* Step 1: Inspect live blocking list */}
                <div className="grid gap-2 rounded-md border border-border bg-surface-chrome p-3 text-xs">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-semibold text-foreground">
                      1. Blocking Kennels &amp; Finalizers
                    </span>
                    <span className="font-mono tabular-nums text-muted-foreground">
                      Terminating: {formatDuration(forceUser.terminatingSeconds)}
                    </span>
                  </div>
                  <p className="font-mono text-muted-foreground">
                    Kennels:{" "}
                    {forceUser.blockingKennels?.length
                      ? forceUser.blockingKennels.join(", ")
                      : "none"}
                  </p>
                  <p className="font-mono text-muted-foreground">
                    Finalizers:{" "}
                    {forceUser.blockingFinalizers?.length
                      ? forceUser.blockingFinalizers.join(", ")
                      : "none"}
                  </p>
                  <label className="mt-1 flex cursor-pointer items-center gap-2 font-medium text-foreground">
                    <input
                      type="checkbox"
                      checked={forceInspected}
                      onChange={(e) => setForceInspected(e.target.checked)}
                    />
                    <span>I have inspected the blocking Kennels and finalizers list above.</span>
                  </label>
                </div>

                {forceError ? (
                  <p
                    role="alert"
                    className="rounded-md border border-status-failed-border bg-status-failed-bg px-3 py-2 text-xs text-status-failed"
                  >
                    {forceError}
                  </p>
                ) : null}

                {/* Step 2: Typed confirmation + orphan acknowledgment */}
                <div className="grid gap-1">
                  <label htmlFor="force-delete-confirm" className="text-xs font-medium text-foreground">
                    2. Type <code className="font-mono">{forceUser.email}</code> or{" "}
                    <code className="font-mono">{forceUser.namespace}</code> to confirm
                  </label>
                  <input
                    id="force-delete-confirm"
                    type="text"
                    value={forceTyped}
                    onChange={(e) => setForceTyped(e.target.value)}
                    placeholder={forceUser.email}
                    className="h-8 rounded-md border border-input bg-card px-2.5 font-mono text-[13px] text-foreground"
                  />
                </div>

                <label className="flex cursor-pointer items-start gap-2 text-xs text-foreground">
                  <input
                    type="checkbox"
                    checked={forceAckOrphans}
                    onChange={(e) => setForceAckOrphans(e.target.checked)}
                    className="mt-0.5"
                  />
                  <span>
                    I acknowledge that bypassing finalizers with <code>agentfarm.dev/force: &quot;true&quot;</code> may leave orphaned cross-namespace GatewayKey ConfigMaps or namespaces requiring orphan-sweeper verification.
                  </span>
                </label>

                <div className="flex justify-end gap-2">
                  <button
                    type="button"
                    onClick={() => setForceUser(null)}
                    className="h-8 cursor-pointer rounded-md border border-input bg-card px-3 text-xs font-medium text-foreground hover:bg-muted"
                  >
                    Cancel
                  </button>
                  <button
                    type="button"
                    disabled={!forceInspected || !forceMatches || !forceAckOrphans || forceInFlight}
                    onClick={() => void handleExecuteForceDelete()}
                    className="h-8 cursor-pointer rounded-md bg-destructive px-3 text-xs font-medium text-destructive-foreground hover:bg-destructive-hover disabled:cursor-not-allowed disabled:opacity-50"
                  >
                    {forceInFlight ? "Force-Deleting…" : "Execute Force-Delete"}
                  </button>
                </div>
              </>
            )}
          </div>
        </div>
      ) : null}
    </section>
  );
}
