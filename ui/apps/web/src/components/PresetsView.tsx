import {
  INITIAL_PRESETS,
  SessionExpiredError,
  type CreatePresetInput,
  type PresetDetail,
  type PresetKind,
  type PresetScope,
  type PresetSummary,
} from "@agent-farm/core";
import {
  AlertTriangle,
  Check,
  Copy,
  Eye,
  Layers,
  Lock,
  Pencil,
  Plus,
  Trash2,
  X,
} from "lucide-react";
import { useMemo, useRef, useState } from "react";
import { controlPlaneClient, usePresetsQuery } from "../hooks/useControlPlane.ts";

interface PresetsViewProps {
  dataMode?: "live" | "demo";
  onSessionExpired?: () => void;
  onNotify: (message: string, tone?: "info" | "error") => void;
}

const KIND_TABS: ReadonlyArray<{ id: PresetKind; label: string; singular: string }> = [
  { id: "persona", label: "Personas", singular: "Persona" },
  { id: "skill", label: "Skills", singular: "Skill" },
  { id: "guardrail", label: "Guardrails", singular: "Guardrail" },
];

const MAX_NAME_LEN = 64;
const MAX_CONTENT_BYTES = 64 * 1024;

function formatUpdatedDate(iso: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toISOString().slice(0, 16).replace("T", " ") + "Z";
}

function scopeLabel(scope: PresetScope): string {
  switch (scope) {
    case "builtin":
      return "Built-in";
    case "team":
      return "Team";
    case "personal":
      return "Personal";
  }
}

export function PresetsView({
  dataMode = "demo",
  onSessionExpired,
  onNotify,
}: PresetsViewProps) {
  const [localPresets, setLocalPresets] = useState<PresetDetail[]>(INITIAL_PRESETS);
  const {
    presets: livePresets,
    isLoading,
    error: liveError,
    refetch,
  } = usePresetsQuery(dataMode === "live", onSessionExpired);

  const allPresets: PresetSummary[] =
    dataMode === "live" ? (livePresets ?? []) : localPresets;
  const loadError =
    dataMode === "live" && liveError && !(liveError instanceof SessionExpiredError)
      ? liveError
      : null;

  const [activeKind, setActiveKind] = useState<PresetKind>("persona");
  const [scopeFilter, setScopeFilter] = useState<"all" | PresetScope>("all");
  const [search, setSearch] = useState("");
  const [copiedId, setCopiedId] = useState<string | null>(null);

  // Slide-over drawer state
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [drawerLoading, setDrawerLoading] = useState(false);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editingBuiltIn, setEditingBuiltIn] = useState(false);
  const [formKind, setFormKind] = useState<PresetKind>("persona");
  const [formName, setFormName] = useState("");
  const [formDesc, setFormDesc] = useState("");
  const [formScope, setFormScope] = useState<"personal" | "team">("personal");
  const [formContent, setFormContent] = useState("");
  const [formErrors, setFormErrors] = useState<string[]>([]);
  const [isSaving, setIsSaving] = useState(false);
  const errorSummaryRef = useRef<HTMLDivElement | null>(null);

  // Delete confirmation dialog state
  const [deletingPreset, setDeletingPreset] = useState<PresetSummary | null>(null);
  const [isDeleting, setIsDeleting] = useState(false);

  const countsByKind = useMemo(() => {
    const counts: Record<PresetKind, number> = { persona: 0, skill: 0, guardrail: 0 };
    for (const p of allPresets) {
      if (p.kind in counts) counts[p.kind] += 1;
    }
    return counts;
  }, [allPresets]);

  const filteredPresets = useMemo(() => {
    const q = search.trim().toLowerCase();
    return allPresets.filter((p) => {
      if (p.kind !== activeKind) return false;
      if (scopeFilter !== "all" && p.scope !== scopeFilter) return false;
      if (!q) return true;
      return (
        p.name.toLowerCase().includes(q) ||
        p.id.toLowerCase().includes(q) ||
        p.description.toLowerCase().includes(q)
      );
    });
  }, [allPresets, activeKind, scopeFilter, search]);

  const handleCopyId = async (id: string) => {
    try {
      await navigator.clipboard.writeText(id);
      setCopiedId(id);
      onNotify(`Copied preset UUID ${id}`);
      window.setTimeout(() => setCopiedId((prev) => (prev === id ? null : prev)), 1500);
    } catch {
      onNotify("Clipboard unavailable; select and copy the UUID manually", "error");
    }
  };

  const openCreateDrawer = () => {
    setEditingId(null);
    setEditingBuiltIn(false);
    setFormKind(activeKind);
    setFormName("");
    setFormDesc("");
    setFormScope("personal");
    setFormContent("");
    setFormErrors([]);
    setDrawerLoading(false);
    setDrawerOpen(true);
  };

  const openEditDrawer = async (summary: PresetSummary) => {
    setEditingId(summary.id);
    setEditingBuiltIn(Boolean(summary.builtIn || summary.scope === "builtin"));
    setFormKind(summary.kind);
    setFormName(summary.name);
    setFormDesc(summary.description);
    setFormScope(summary.scope === "team" ? "team" : "personal");
    setFormContent("");
    setFormErrors([]);
    setDrawerOpen(true);

    if (dataMode === "live") {
      setDrawerLoading(true);
      try {
        const res = await controlPlaneClient.getPreset(summary.id);
        setFormKind(res.preset.kind);
        setFormName(res.preset.name);
        setFormDesc(res.preset.description);
        setFormScope(res.preset.scope === "team" ? "team" : "personal");
        setFormContent(res.preset.content);
        setEditingBuiltIn(Boolean(res.preset.builtIn || res.preset.scope === "builtin"));
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          onSessionExpired?.();
        } else {
          setFormErrors([
            err instanceof Error ? err.message : "Failed to load preset content.",
          ]);
        }
      } finally {
        setDrawerLoading(false);
      }
      return;
    }

    const found = localPresets.find((p) => p.id === summary.id);
    setFormContent(found?.content ?? "");
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    if (isSaving || editingBuiltIn) return;

    const errs: string[] = [];
    const trimmedName = formName.trim();
    if (!trimmedName) {
      errs.push("Preset name is required.");
    } else if (trimmedName.length > MAX_NAME_LEN) {
      errs.push(`Preset name must be ${MAX_NAME_LEN} characters or fewer.`);
    }
    if (!formContent.trim()) {
      errs.push("Prompt / content body must not be empty.");
    } else if (new TextEncoder().encode(formContent).length > MAX_CONTENT_BYTES) {
      errs.push("Content exceeds the 64 KiB server limit.");
    }

    if (errs.length > 0) {
      setFormErrors(errs);
      window.setTimeout(() => errorSummaryRef.current?.focus(), 0);
      return;
    }

    setFormErrors([]);
    const input: CreatePresetInput = {
      kind: formKind,
      name: trimmedName,
      description: formDesc.trim(),
      scope: formScope,
      content: formContent,
    };

    if (dataMode === "live") {
      setIsSaving(true);
      try {
        if (editingId) {
          await controlPlaneClient.updatePreset(editingId, input);
          onNotify(`Updated preset "${trimmedName}"`);
        } else {
          await controlPlaneClient.createPreset(input);
          onNotify(`Created preset "${trimmedName}"`);
        }
        setActiveKind(formKind);
        setDrawerOpen(false);
        void refetch();
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          onSessionExpired?.();
        } else {
          setFormErrors([
            err instanceof Error ? err.message : "Failed to save preset.",
          ]);
          window.setTimeout(() => errorSummaryRef.current?.focus(), 0);
        }
      } finally {
        setIsSaving(false);
      }
      return;
    }

    const now = new Date().toISOString();
    if (editingId) {
      setLocalPresets((prev) =>
        prev.map((p) =>
          p.id === editingId
            ? {
                ...p,
                kind: input.kind,
                name: input.name,
                description: input.description ?? "",
                scope: input.scope ?? "personal",
                team: input.scope === "team" ? "platform" : undefined,
                content: input.content,
                updatedAt: now,
              }
            : p
        )
      );
      onNotify(`Updated preset "${trimmedName}"`);
    } else {
      const uuid =
        typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
          ? crypto.randomUUID()
          : `11111111-2222-4333-8444-${String(Date.now()).slice(-12).padStart(12, "0")}`;
      const created: PresetDetail = {
        id: uuid,
        kind: input.kind,
        name: input.name,
        description: input.description ?? "",
        scope: input.scope ?? "personal",
        owner: "okta|alex",
        team: input.scope === "team" ? "platform" : undefined,
        updatedAt: now,
        content: input.content,
      };
      setLocalPresets((prev) => [created, ...prev]);
      onNotify(`Created preset "${trimmedName}"`);
    }
    setActiveKind(formKind);
    setDrawerOpen(false);
  };

  const handleConfirmDelete = async (target: PresetSummary) => {
    if (isDeleting) return;
    if (dataMode === "live") {
      setIsDeleting(true);
      try {
        await controlPlaneClient.deletePreset(target.id);
        setDeletingPreset(null);
        onNotify(`Deleted preset "${target.name}"`);
        void refetch();
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          onSessionExpired?.();
        } else {
          onNotify(
            err instanceof Error ? err.message : `Failed to delete "${target.name}"`,
            "error"
          );
        }
      } finally {
        setIsDeleting(false);
      }
      return;
    }

    setLocalPresets((prev) => prev.filter((p) => p.id !== target.id));
    setDeletingPreset(null);
    onNotify(`Deleted preset "${target.name}"`);
  };

  const activeTabMeta = KIND_TABS.find((t) => t.id === activeKind) ?? KIND_TABS[0];

  return (
    <section aria-label="Presets" className="relative flex flex-1 flex-col gap-5 bg-card p-4 lg:p-6">
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border pb-4">
        <div>
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-xl font-semibold tracking-tight text-foreground">Presets</h1>
            <span className="inline-flex h-6 items-center rounded-full border border-border bg-muted px-2.5 font-mono text-xs text-muted-foreground">
              {dataMode === "live" ? "Live PresetService" : "Demo Fixtures"}
            </span>
          </div>
          <p className="mt-0.5 text-xs text-muted-foreground">
            Reusable Personas, Skills, and Guardrails mounted read-only as ConfigMaps (<code>PresetsReady</code>) when launching sandboxes.
          </p>
        </div>
        <button
          type="button"
          onClick={openCreateDrawer}
          className="inline-flex min-h-11 cursor-pointer items-center gap-1.5 rounded-md bg-primary px-3 text-[13px] font-medium text-primary-foreground hover:bg-primary-hover lg:min-h-0 lg:h-8"
        >
          <Plus className="h-3.5 w-3.5" aria-hidden="true" />
          <span>New {activeTabMeta.singular}</span>
        </button>
      </div>

      {loadError ? (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-status-failed-border bg-status-failed-bg px-3 py-2.5 text-xs text-status-failed"
        >
          <span className="inline-flex items-center gap-1.5 font-medium">
            <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
            <span>
              {loadError instanceof Error ? loadError.message : "Unable to load presets."}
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

      {/* 3-Tab Segmented Bar + Scope/Search Filters */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div
          role="tablist"
          aria-label="Preset category"
          className="inline-flex rounded-md border border-border bg-muted p-0.5"
        >
          {KIND_TABS.map((tab) => {
            const active = activeKind === tab.id;
            return (
              <button
                key={tab.id}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() => setActiveKind(tab.id)}
                className={`inline-flex min-h-11 cursor-pointer items-center gap-1.5 rounded px-3 text-xs font-medium transition-colors lg:min-h-0 lg:h-7 ${
                  active
                    ? "bg-card text-foreground shadow-[inset_0_0_0_1px_var(--af-border)]"
                    : "text-muted-foreground hover:text-foreground"
                }`}
              >
                <span>{tab.label}</span>
                <span className="font-mono text-xs tabular-nums opacity-80">
                  {countsByKind[tab.id]}
                </span>
              </button>
            );
          })}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <label htmlFor="preset-scope-filter" className="sr-only">
            Filter by scope
          </label>
          <select
            id="preset-scope-filter"
            value={scopeFilter}
            onChange={(e) => setScopeFilter(e.target.value as "all" | PresetScope)}
            className="min-h-11 rounded-md border border-input bg-card px-2.5 text-xs text-foreground lg:min-h-0 lg:h-8"
          >
            <option value="all">All scopes</option>
            <option value="personal">Personal</option>
            <option value="team">Team</option>
            <option value="builtin">Built-in</option>
          </select>

          <label htmlFor="preset-search" className="sr-only">
            Filter presets by name or UUID
          </label>
          <input
            id="preset-search"
            type="search"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Filter name or UUID…"
            className="min-h-11 w-56 rounded-md border border-input bg-card px-2.5 text-xs text-foreground lg:min-h-0 lg:h-8"
          />
        </div>
      </div>

      {/* Mobile Labeled Cards (< 1024px) */}
      <div className="grid gap-3 lg:hidden">
        {filteredPresets.length === 0 ? (
          <div className="rounded-md border border-dashed border-border-strong p-6 text-center">
            <Layers className="mx-auto mb-2 h-5 w-5 text-muted-foreground" aria-hidden="true" />
            <p className="text-xs font-medium text-foreground">
              No {activeTabMeta.label.toLowerCase()} match your filters
            </p>
            <div className="mt-3 flex justify-center gap-2">
              {search || scopeFilter !== "all" ? (
                <button
                  type="button"
                  onClick={() => {
                    setSearch("");
                    setScopeFilter("all");
                  }}
                  className="inline-flex min-h-11 cursor-pointer items-center rounded-md border border-input bg-card px-3 text-xs font-medium"
                >
                  Clear Filters
                </button>
              ) : null}
              <button
                type="button"
                onClick={openCreateDrawer}
                className="inline-flex min-h-11 cursor-pointer items-center rounded-md bg-primary px-3 text-xs font-medium text-primary-foreground"
              >
                New {activeTabMeta.singular}
              </button>
            </div>
          </div>
        ) : (
          filteredPresets.map((p) => {
            const isBuiltIn = Boolean(p.builtIn || p.scope === "builtin");
            return (
              <article
                key={`card-${p.id}`}
                className="grid gap-2 rounded-md border border-border bg-card p-3.5 text-xs"
              >
                <div className="flex items-start justify-between gap-2">
                  <div>
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="font-semibold text-foreground">{p.name}</span>
                      {isBuiltIn ? (
                        <span className="inline-flex items-center gap-1 rounded-full border border-border bg-muted px-2 py-0.5 text-[11px] font-medium text-muted-foreground">
                          <Lock className="h-3 w-3" aria-hidden="true" />
                          Read-only
                        </span>
                      ) : null}
                    </div>
                    {p.description ? (
                      <p className="mt-0.5 text-muted-foreground">{p.description}</p>
                    ) : null}
                  </div>
                  <span className="rounded-full border border-border bg-surface-chrome px-2 py-0.5 text-xs font-medium text-foreground">
                    {scopeLabel(p.scope)}
                  </span>
                </div>
                <dl className="grid gap-1">
                  <div className="flex items-center justify-between gap-2">
                    <dt className="text-muted-foreground">UUID</dt>
                    <dd className="flex items-center gap-1.5 font-mono text-[13px]">
                      <span className="truncate max-w-[180px]">{p.id}</span>
                      <button
                        type="button"
                        onClick={() => void handleCopyId(p.id)}
                        aria-label={`Copy UUID for ${p.name}`}
                        className="inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded hover:bg-muted"
                      >
                        {copiedId === p.id ? (
                          <Check className="h-3.5 w-3.5 text-status-ready" aria-hidden="true" />
                        ) : (
                          <Copy className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
                        )}
                      </button>
                    </dd>
                  </div>
                  <div className="flex justify-between gap-2">
                    <dt className="text-muted-foreground">Updated</dt>
                    <dd className="font-mono tabular-nums text-muted-foreground">
                      {formatUpdatedDate(p.updatedAt)}
                    </dd>
                  </div>
                </dl>
                <div className="flex gap-2 pt-1">
                  <button
                    type="button"
                    onClick={() => void openEditDrawer(p)}
                    className="inline-flex min-h-11 flex-1 cursor-pointer items-center justify-center gap-1.5 rounded-md border border-input bg-card px-3 text-xs font-medium text-foreground hover:bg-muted"
                  >
                    {isBuiltIn ? (
                      <>
                        <Eye className="h-3.5 w-3.5" aria-hidden="true" />
                        <span>Inspect</span>
                      </>
                    ) : (
                      <>
                        <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
                        <span>Edit</span>
                      </>
                    )}
                  </button>
                  {!isBuiltIn ? (
                    <button
                      type="button"
                      onClick={() => setDeletingPreset(p)}
                      aria-label={`Delete preset ${p.name}`}
                      className="inline-flex min-h-11 min-w-11 cursor-pointer items-center justify-center rounded-md border border-status-failed text-status-failed hover:bg-status-failed-bg"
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

      {/* Desktop Semantic Table (>= 1024px) */}
      <div className="hidden overflow-x-auto rounded-md border border-border lg:block">
        <table className="w-full border-collapse text-left">
          <caption className="sr-only">
            {activeTabMeta.label} presets with UUID, scope, last updated timestamp, and actions
          </caption>
          <thead>
            <tr className="border-b border-border bg-muted text-xs font-medium text-muted-foreground">
              <th scope="col" className="px-3 py-2">Name</th>
              <th scope="col" className="px-3 py-2">UUID</th>
              <th scope="col" className="px-3 py-2">Scope</th>
              <th scope="col" className="px-3 py-2">Updated</th>
              <th scope="col" className="px-3 py-2">Actions</th>
            </tr>
          </thead>
          <tbody>
            {isLoading ? (
              [0, 1, 2].map((i) => (
                <tr key={`skel-${i}`} className="h-14 border-t border-border first:border-t-0" aria-busy="true">
                  <td colSpan={5} className="px-3 py-3">
                    <div className="grid grid-cols-4 gap-3" role="status">
                      <span className="sr-only">Loading presets</span>
                      <div className="h-3 rounded bg-muted" aria-hidden="true" />
                      <div className="h-3 rounded bg-muted" aria-hidden="true" />
                      <div className="h-3 rounded bg-muted" aria-hidden="true" />
                      <div className="h-3 rounded bg-muted" aria-hidden="true" />
                    </div>
                  </td>
                </tr>
              ))
            ) : filteredPresets.length === 0 ? (
              <tr>
                <td colSpan={5} className="p-8 text-center">
                  <p className="text-xs font-medium text-foreground">
                    No {activeTabMeta.label.toLowerCase()} found
                  </p>
                  <p className="mt-1 text-xs text-muted-foreground">
                    Create a reusable {activeTabMeta.singular.toLowerCase()} to attach when launching new sandboxes.
                  </p>
                  <div className="mt-3 flex justify-center gap-2">
                    {search || scopeFilter !== "all" ? (
                      <button
                        type="button"
                        onClick={() => {
                          setSearch("");
                          setScopeFilter("all");
                        }}
                        className="h-7 cursor-pointer rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
                      >
                        Clear Filters
                      </button>
                    ) : null}
                    <button
                      type="button"
                      onClick={openCreateDrawer}
                      className="h-7 cursor-pointer rounded-md bg-primary px-2.5 text-xs font-medium text-primary-foreground hover:bg-primary-hover"
                    >
                      New {activeTabMeta.singular}
                    </button>
                  </div>
                </td>
              </tr>
            ) : (
              filteredPresets.map((p) => {
                const isBuiltIn = Boolean(p.builtIn || p.scope === "builtin");
                return (
                  <tr
                    key={p.id}
                    className="h-14 border-t border-border first:border-t-0 hover:bg-muted"
                  >
                    <th scope="row" className="px-3 py-2 font-normal">
                      <div className="flex flex-col">
                        <span className="inline-flex items-center gap-1.5 text-sm font-semibold text-foreground">
                          <span>{p.name}</span>
                          {isBuiltIn ? (
                            <span className="inline-flex items-center gap-1 rounded-full border border-border bg-surface-chrome px-2 py-0.5 text-xs font-medium text-muted-foreground">
                              <Lock className="h-3 w-3" aria-hidden="true" />
                              Read-only
                            </span>
                          ) : null}
                        </span>
                        {p.description ? (
                          <span className="max-w-md truncate text-xs text-muted-foreground">
                            {p.description}
                          </span>
                        ) : null}
                      </div>
                    </th>
                    <td className="whitespace-nowrap px-3 py-2">
                      <div className="inline-flex items-center gap-1.5 font-mono text-[13px] text-foreground">
                        <span>{p.id}</span>
                        <button
                          type="button"
                          onClick={() => void handleCopyId(p.id)}
                          aria-label={`Copy UUID for ${p.name}`}
                          className="inline-flex h-6 w-6 cursor-pointer items-center justify-center rounded text-muted-foreground hover:bg-surface-chrome hover:text-foreground"
                        >
                          {copiedId === p.id ? (
                            <Check className="h-3.5 w-3.5 text-status-ready" aria-hidden="true" />
                          ) : (
                            <Copy className="h-3.5 w-3.5" aria-hidden="true" />
                          )}
                        </button>
                      </div>
                    </td>
                    <td className="whitespace-nowrap px-3 py-2 text-xs">
                      <span className="inline-flex items-center rounded-full border border-border bg-surface-chrome px-2 py-0.5 font-medium text-foreground">
                        {scopeLabel(p.scope)}
                        {p.team ? ` · ${p.team}` : ""}
                      </span>
                    </td>
                    <td className="whitespace-nowrap px-3 py-2 font-mono text-xs tabular-nums text-muted-foreground">
                      {formatUpdatedDate(p.updatedAt)}
                    </td>
                    <td className="whitespace-nowrap px-3 py-2">
                      <div className="inline-flex items-center gap-1.5">
                        <button
                          type="button"
                          onClick={() => void openEditDrawer(p)}
                          className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
                        >
                          {isBuiltIn ? (
                            <>
                              <Eye className="h-3.5 w-3.5" aria-hidden="true" />
                              <span>View</span>
                            </>
                          ) : (
                            <>
                              <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
                              <span>Edit</span>
                            </>
                          )}
                        </button>
                        {!isBuiltIn ? (
                          <button
                            type="button"
                            onClick={() => setDeletingPreset(p)}
                            aria-label={`Delete preset ${p.name}`}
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

      {/* Create / Edit Slide-over Drawer (420px) */}
      {drawerOpen ? (
        <div
          className="fixed inset-0 z-50 flex justify-end bg-[#090D16]/45"
          role="dialog"
          aria-modal="true"
          aria-labelledby="preset-drawer-title"
        >
          <div className="flex h-full w-full max-w-[420px] flex-col border-l border-border bg-card shadow-modal">
            <div className="flex items-start justify-between gap-2 border-b border-border p-4">
              <div>
                <div className="flex flex-wrap items-center gap-2">
                  <h2 id="preset-drawer-title" className="text-[15px] font-semibold text-foreground">
                    {editingId
                      ? editingBuiltIn
                        ? "Built-in Preset"
                        : "Edit Preset"
                      : "Create Preset"}
                  </h2>
                  {editingBuiltIn ? (
                    <span className="inline-flex items-center gap-1 rounded-full border border-status-provisioning-border bg-status-provisioning-bg px-2 py-0.5 text-xs font-medium text-status-provisioning">
                      <Lock className="h-3 w-3" aria-hidden="true" />
                      Read-only Built-in
                    </span>
                  ) : null}
                </div>
                {editingId ? (
                  <p className="mt-0.5 font-mono text-xs text-muted-foreground">{editingId}</p>
                ) : null}
              </div>
              <button
                type="button"
                onClick={() => setDrawerOpen(false)}
                aria-label="Close preset drawer"
                className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                <X className="h-4 w-4" aria-hidden="true" />
              </button>
            </div>

            <form
              onSubmit={(e) => void handleSave(e)}
              noValidate
              className="flex flex-1 flex-col gap-4 overflow-y-auto p-4"
            >
              {formErrors.length > 0 ? (
                <div
                  ref={errorSummaryRef}
                  role="alert"
                  tabIndex={-1}
                  className="rounded-md border border-status-failed-border bg-status-failed-bg p-3 text-xs text-status-failed focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
                >
                  <p className="font-semibold">Fix validation issues before saving:</p>
                  <ul className="mt-1 list-disc space-y-0.5 pl-4">
                    {formErrors.map((err) => (
                      <li key={err}>{err}</li>
                    ))}
                  </ul>
                </div>
              ) : null}

              {drawerLoading ? (
                <p className="text-xs text-muted-foreground" role="status">
                  Loading preset content…
                </p>
              ) : (
                <>
                  <div className="grid grid-cols-2 gap-3">
                    <div className="grid gap-1">
                      <label htmlFor="preset-kind-select" className="text-xs font-medium text-foreground">
                        Category
                      </label>
                      <select
                        id="preset-kind-select"
                        value={formKind}
                        disabled={editingBuiltIn}
                        onChange={(e) => setFormKind(e.target.value as PresetKind)}
                        className="h-8 rounded-md border border-input bg-card px-2 text-xs text-foreground disabled:opacity-60"
                      >
                        <option value="persona">Persona</option>
                        <option value="skill">Skill</option>
                        <option value="guardrail">Guardrail</option>
                      </select>
                    </div>
                    <div className="grid gap-1">
                      <label htmlFor="preset-scope-select" className="text-xs font-medium text-foreground">
                        Scope
                      </label>
                      <select
                        id="preset-scope-select"
                        value={formScope}
                        disabled={editingBuiltIn}
                        onChange={(e) => setFormScope(e.target.value as "personal" | "team")}
                        className="h-8 rounded-md border border-input bg-card px-2 text-xs text-foreground disabled:opacity-60"
                      >
                        <option value="personal">Personal</option>
                        <option value="team">Team</option>
                      </select>
                    </div>
                  </div>

                  <div className="grid gap-1">
                    <label htmlFor="preset-name-input" className="text-xs font-medium text-foreground">
                      Name * (max {MAX_NAME_LEN} chars)
                    </label>
                    <input
                      id="preset-name-input"
                      type="text"
                      value={formName}
                      readOnly={editingBuiltIn}
                      onChange={(e) => setFormName(e.target.value)}
                      placeholder="e.g. Principal Go Reviewer"
                      className="h-8 rounded-md border border-input bg-card px-2.5 text-sm text-foreground read-only:bg-muted"
                    />
                  </div>

                  <div className="grid gap-1">
                    <label htmlFor="preset-desc-input" className="text-xs font-medium text-foreground">
                      Description
                    </label>
                    <input
                      id="preset-desc-input"
                      type="text"
                      value={formDesc}
                      readOnly={editingBuiltIn}
                      onChange={(e) => setFormDesc(e.target.value)}
                      placeholder="Short operational summary"
                      className="h-8 rounded-md border border-input bg-card px-2.5 text-sm text-foreground read-only:bg-muted"
                    />
                  </div>

                  <div className="grid flex-1 gap-1">
                    <label htmlFor="preset-content-input" className="text-xs font-medium text-foreground">
                      Prompt / Content Body * (max 64 KiB)
                    </label>
                    <textarea
                      id="preset-content-input"
                      rows={10}
                      value={formContent}
                      readOnly={editingBuiltIn}
                      onChange={(e) => setFormContent(e.target.value)}
                      placeholder="Markdown prompt, instructions, or guardrail rules…"
                      className="min-h-[200px] rounded-md border border-input bg-card p-2.5 font-mono text-[13px] text-foreground read-only:bg-muted"
                    />
                  </div>
                </>
              )}

              <div className="flex justify-end gap-2 border-t border-border pt-3">
                <button
                  type="button"
                  onClick={() => setDrawerOpen(false)}
                  className="h-8 cursor-pointer rounded-md border border-input bg-card px-3 text-xs font-medium text-foreground hover:bg-muted"
                >
                  {editingBuiltIn ? "Close" : "Cancel"}
                </button>
                {!editingBuiltIn ? (
                  <button
                    type="submit"
                    disabled={isSaving || drawerLoading}
                    className="h-8 cursor-pointer rounded-md bg-primary px-3 text-xs font-medium text-primary-foreground hover:bg-primary-hover disabled:cursor-not-allowed disabled:opacity-60"
                  >
                    {isSaving ? "Saving…" : editingId ? "Save Changes" : "Create Preset"}
                  </button>
                ) : null}
              </div>
            </form>
          </div>
        </div>
      ) : null}

      {/* Delete Preset Confirmation Dialog */}
      {deletingPreset ? (
        <div
          className="fixed inset-0 z-60 flex items-center justify-center bg-[#090D16]/60 p-4"
          role="dialog"
          aria-modal="true"
          aria-labelledby="delete-preset-title"
        >
          <div className="grid w-full max-w-md gap-4 rounded-lg border border-status-failed-border bg-card p-5 shadow-modal">
            <div>
              <h2 id="delete-preset-title" className="text-base font-semibold text-foreground">
                Delete Preset &ldquo;{deletingPreset.name}&rdquo;?
              </h2>
              <p className="mt-1 font-mono text-xs text-muted-foreground">{deletingPreset.id}</p>
            </div>
            <div className="rounded-md border border-status-provisioning-border bg-status-provisioning-bg px-3 py-2.5 text-xs text-status-provisioning">
              <strong>Snapshot retention notice:</strong> Existing running sandboxes keep their mounted ConfigMap snapshot (<code>PresetsReady</code>). Newly created sandboxes referencing this UUID will fail preset resolution.
            </div>
            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setDeletingPreset(null)}
                className="h-8 cursor-pointer rounded-md border border-input bg-card px-3 text-xs font-medium text-foreground hover:bg-muted"
              >
                Cancel
              </button>
              <button
                type="button"
                disabled={isDeleting}
                onClick={() => void handleConfirmDelete(deletingPreset)}
                className="h-8 cursor-pointer rounded-md bg-destructive px-3 text-xs font-medium text-destructive-foreground hover:bg-destructive-hover disabled:cursor-not-allowed disabled:opacity-60"
              >
                {isDeleting ? "Deleting…" : "Delete Preset"}
              </button>
            </div>
          </div>
        </div>
      ) : null}
    </section>
  );
}
