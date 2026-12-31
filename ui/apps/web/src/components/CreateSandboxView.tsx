import {
  createSandboxSchema,
  FULL_USER_NAMESPACE,
  INITIAL_PRESETS,
  SessionExpiredError,
  tokenStore,
  type CreateSandboxInput,
  type PresetSummary,
  type RawKennelPhase,
  type Sandbox,
} from "@agent-farm/core";
import { AlertTriangle, ArrowLeft, ChevronDown, ChevronRight } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import {
  controlPlaneClient,
  usePresetsQuery,
  useProfilesQuery,
} from "../hooks/useControlPlane.ts";

interface CreateSandboxViewProps {
  existingIds: string[];
  quotaUsed: number;
  quotaLimit: number;
  dataMode?: "live" | "demo";
  onSessionExpired?: () => void;
  onCancel: () => void;
  onCreated: (sandbox: Sandbox) => void;
  onNotify: (message: string, tone?: "info" | "error") => void;
}

type CredMode = "none" | "reuse" | "path" | "write";

interface FieldError {
  field: string;
  id: string;
  message: string;
}

export function CreateSandboxView({
  existingIds,
  quotaUsed,
  quotaLimit,
  dataMode = "demo",
  onSessionExpired,
  onCancel,
  onCreated,
  onNotify,
}: CreateSandboxViewProps) {
  const { profiles } = useProfilesQuery(dataMode === "live", onSessionExpired);
  const { presets: livePresets } = usePresetsQuery(dataMode === "live", onSessionExpired);
  const availablePresets: PresetSummary[] =
    dataMode === "live" ? (livePresets ?? []) : INITIAL_PRESETS;
  const personaPresets = useMemo(
    () => availablePresets.filter((p) => p.kind === "persona"),
    [availablePresets]
  );
  const skillPresets = useMemo(
    () => availablePresets.filter((p) => p.kind === "skill"),
    [availablePresets]
  );
  const guardrailPresets = useMemo(
    () => availablePresets.filter((p) => p.kind === "guardrail"),
    [availablePresets]
  );
  const [selectedPersonaId, setSelectedPersonaId] = useState<string>("");
  const [selectedSkillIds, setSelectedSkillIds] = useState<string[]>([]);
  const [selectedGuardrailIds, setSelectedGuardrailIds] = useState<string[]>([]);
  const [profile, setProfile] = useState(profiles[0]?.name ?? "terminal");
  const [name, setName] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [repoURL, setRepoURL] = useState("");
  const [gitRef, setGitRef] = useState("");
  const [credMode, setCredMode] = useState<CredMode>("none");
  const [mcpServersText, setMcpServersText] = useState("");
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [failedPodPolicy, setFailedPodPolicy] = useState<"Recreate" | "Retain">("Recreate");
  const [deletionPolicy, setDeletionPolicy] = useState<"Delete" | "Retain">("Delete");
  const [cpu, setCpu] = useState("4");
  const [memoryGi, setMemoryGi] = useState("8");
  const [portsText, setPortsText] = useState("");
  const [envText, setEnvText] = useState("");
  const [errors, setErrors] = useState<FieldError[]>([]);
  const [isSubmitting, setIsSubmitting] = useState(false);
  const errorSummaryRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (profiles.length > 0 && !profiles.some((p) => p.name === profile)) {
      setProfile(profiles[0].name);
    }
  }, [profiles, profile]);

  const errorMap = new Map(errors.map((e) => [e.field, e.message]));

  const parseEnvMap = (raw: string): Record<string, string> => {
    const out: Record<string, string> = {};
    for (const line of raw.split("\n")) {
      const trimmed = line.trim();
      if (!trimmed) continue;
      const eq = trimmed.indexOf("=");
      if (eq === -1) {
        out[trimmed] = "";
      } else {
        out[trimmed.slice(0, eq).trim()] = trimmed.slice(eq + 1).trim();
      }
    }
    return out;
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (isSubmitting) return;

    const mcpServerNames =
      credMode === "none"
        ? []
        : mcpServersText
            .split(",")
            .map((s) => s.trim())
            .filter(Boolean);

    const ports = portsText
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean)
      .map((s) => Number(s));

    const selectedPresets = [
      ...(selectedPersonaId ? [selectedPersonaId] : []),
      ...selectedSkillIds,
      ...selectedGuardrailIds,
    ];

    const payload: CreateSandboxInput = {
      name: name.trim(),
      profile,
      displayName: displayName.trim(),
      repoURL: repoURL.trim(),
      gitRef: gitRef.trim(),
      operatingMode: "Running",
      failedPodPolicy,
      deletionPolicy,
      mcpServerNames,
      presets: selectedPresets,
      overrides: showAdvanced
        ? {
            cpu: Number(cpu),
            memoryGi: Number(memoryGi),
            ports: ports.filter((n) => !Number.isNaN(n)),
            env: parseEnvMap(envText),
          }
        : undefined,
    };

    const parsed = createSandboxSchema.safeParse(payload);
    const nextErrors: FieldError[] = [];

    if (!parsed.success) {
      for (const issue of parsed.error.issues) {
        const key = issue.path.join(".") || "form";
        const domId =
          key === "name"
            ? "sandbox-id-input"
            : key === "displayName"
              ? "display-name-input"
              : key === "repoURL"
                ? "repo-url-input"
                : key === "gitRef"
                  ? "git-ref-input"
                  : key.startsWith("overrides.env")
                    ? "env-input"
                    : key.startsWith("overrides.ports")
                      ? "ports-input"
                      : key.startsWith("overrides.cpu")
                        ? "cpu-input"
                        : key.startsWith("overrides.memoryGi")
                          ? "memory-input"
                          : "sandbox-id-input";
        if (!nextErrors.some((err) => err.field === key)) {
          nextErrors.push({ field: key, id: domId, message: issue.message });
        }
      }
    }

    if (name.trim() && existingIds.includes(name.trim())) {
      nextErrors.push({
        field: "name",
        id: "sandbox-id-input",
        message: `Sandbox ID "${name.trim()}" already exists in your namespace.`,
      });
    }

    if (portsText.trim() && ports.some((n) => Number.isNaN(n))) {
      nextErrors.push({
        field: "overrides.ports",
        id: "ports-input",
        message: "Ports must be comma-separated integers between 1024 and 65535.",
      });
    }

    if (nextErrors.length > 0) {
      setErrors(nextErrors);
      window.setTimeout(() => errorSummaryRef.current?.focus(), 0);
      return;
    }

    setErrors([]);
    setIsSubmitting(true);

    if (dataMode === "live") {
      try {
        const resp = await controlPlaneClient.createSandbox(payload);
        if (resp.token) {
          const selectedProfile = profiles.find((p) => p.name === profile);
          tokenStore.set({
            token: resp.token,
            namespace: resp.namespace,
            sandboxId: resp.kennelName,
            launchPort: selectedProfile?.defaultPort ?? 7681,
            expiresAtUnix: resp.expiresAtUnix,
            scope: "browser-session",
          });
        }
        const phase = (resp.phase ?? "Pending") as RawKennelPhase;
        const created: Sandbox = {
          id: resp.kennelName,
          displayName: displayName.trim() || undefined,
          ownerHandle: "alex",
          namespace: resp.namespace,
          profile,
          rawPhase: phase,
          repoDisplay: repoURL.trim()
            ? `${repoURL.trim().replace(/^https:\/\/github\.com\//, "").replace(/\.git$/, "")}@${gitRef.trim() || "main"}`
            : "—",
          expiresIn: "72h",
          requestId: resp.kennelName,
          gatewayKeyRef: "Pending (waits on credentials)",
          resourcesSummary: `${cpu} CPU · ${memoryGi}Gi · ${failedPodPolicy}`,
          generation: 1,
          conditions: [],
        };
        onCreated(created);
        onNotify(`Created sandbox ${created.id} (idempotency key: ${created.id})`);
      } catch (err) {
        if (err instanceof SessionExpiredError) {
          onSessionExpired?.();
        } else {
          onNotify(err instanceof Error ? err.message : "Failed to create sandbox", "error");
        }
      } finally {
        setIsSubmitting(false);
      }
      return;
    }

    const reqId = `req_${Math.random().toString(16).slice(2, 18)}`;
    const newSandbox: Sandbox = {
      id: name.trim(),
      displayName: displayName.trim() || undefined,
      ownerHandle: "alex",
      namespace: FULL_USER_NAMESPACE,
      profile,
      rawPhase: "Pending",
      repoDisplay: repoURL.trim()
        ? `${repoURL.trim().replace(/^https:\/\/github\.com\//, "").replace(/\.git$/, "")}@${gitRef.trim() || "main"}`
        : "—",
      expiresIn: "72h",
      requestId: reqId,
      gatewayKeyRef: "Pending (waits on credentials)",
      resourcesSummary: `${cpu} CPU · ${memoryGi}Gi · ${failedPodPolicy}`,
      generation: 1,
      observedGeneration: 0,
      diagnosis: {
        title: "Provisioning started (gen 1)",
        body: "Kennel CR created. Polling reconcile status every 3s until Ready.",
        severity: "info",
      },
      conditions: [
        { type: "NamespaceReady", label: "User namespace ready", status: "True", reason: "Created", lastTransitionTime: "just now" },
        { type: "ProfileValid", label: "Profile contract valid", status: "True", reason: "ContractSatisfied", lastTransitionTime: "just now" },
        { type: "CredentialsSynced", label: "Syncing MCP credentials", status: "Unknown", reason: "Pending", lastTransitionTime: "just now" },
        { type: "GatewayKeyReady", label: "Waiting to issue GatewayKey", status: "False", reason: "WaitingOnCredentials", lastTransitionTime: "just now" },
        { type: "PresetsReady", label: "Presets bundle pending", status: "False", reason: "WaitingOnDependencies", lastTransitionTime: "just now" },
        { type: "Ready", label: "Waiting for sandbox pod", status: "False", reason: "Pending", lastTransitionTime: "just now", observedGeneration: 0 },
      ],
    };

    window.setTimeout(() => {
      setIsSubmitting(false);
      onCreated(newSandbox);
      onNotify(`Created sandbox ${newSandbox.id} (idempotency key: ${newSandbox.id})`);
    }, 250);
  };

  const togglePresetId = (
    id: string,
    setter: React.Dispatch<React.SetStateAction<string[]>>
  ) => {
    setter((prev) =>
      prev.includes(id) ? prev.filter((item) => item !== id) : [...prev, id]
    );
  };

  const selectedPresetsCount =
    (selectedPersonaId ? 1 : 0) + selectedSkillIds.length + selectedGuardrailIds.length;
  const quotaFull = quotaUsed >= quotaLimit;

  return (
    <section aria-label="Create Sandbox" className="flex flex-1 flex-col bg-card p-4 lg:p-6">
      <div className="mb-5 flex flex-wrap items-center justify-between gap-3 border-b border-border pb-4">
        <div className="flex items-center gap-3">
          <button
            type="button"
            onClick={onCancel}
            className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
          >
            <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
            <span>Back</span>
          </button>
          <div>
            <h1 className="text-xl font-semibold tracking-tight text-foreground">
              New Sandbox
            </h1>
            <p className="text-xs text-muted-foreground">
              Choose a verified SandboxTemplate profile and a readable Sandbox ID unique to your namespace.
            </p>
          </div>
        </div>
        <span
          className={`inline-flex h-6 items-center rounded-full border px-2.5 text-xs font-medium tabular-nums ${
            quotaFull
              ? "border-status-failed-border bg-status-failed-bg text-status-failed"
              : "border-border bg-muted text-muted-foreground"
          }`}
        >
          Quota: {quotaUsed} / {quotaLimit}
        </span>
      </div>

      {quotaFull ? (
        <div
          role="note"
          className="mb-4 flex items-start gap-2 rounded-md border border-status-provisioning-border bg-status-provisioning-bg px-3 py-2.5 text-xs text-status-provisioning"
        >
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
          <div>
            <strong>Namespace quota is full ({quotaUsed}/{quotaLimit}):</strong> Creating a new sandbox may be rejected at Kubernetes admission until an idle or terminating sandbox finishes cleanup.
          </div>
        </div>
      ) : null}

      {errors.length > 0 ? (
        <div
          ref={errorSummaryRef}
          role="alert"
          tabIndex={-1}
          aria-labelledby="create-error-summary-title"
          className="mb-4 rounded-md border border-status-failed-border bg-status-failed-bg p-3 text-xs text-status-failed focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
        >
          <h2 id="create-error-summary-title" className="font-semibold">
            Fix {errors.length} validation {errors.length === 1 ? "issue" : "issues"} before creating the sandbox
          </h2>
          <ul className="mt-1.5 list-disc space-y-1 pl-4">
            {errors.map((err) => (
              <li key={`${err.field}-${err.message}`}>
                <a href={`#${err.id}`} className="underline">
                  {err.message}
                </a>
              </li>
            ))}
          </ul>
        </div>
      ) : null}

      <form onSubmit={handleSubmit} noValidate className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_320px]">
        <div className="grid gap-6">
          {/* Step 1: Profile */}
          <fieldset className="grid gap-2.5">
            <legend className="text-[15px] font-semibold text-foreground">
              1. Profile (SandboxTemplate)
            </legend>
            <div className="grid gap-2.5 sm:grid-cols-3">
              {profiles.map((p) => {
                const selected = profile === p.name;
                return (
                  <label
                    key={p.name}
                    className={`flex cursor-pointer flex-col gap-1 rounded-md border p-3 text-xs transition-colors ${
                      selected
                        ? "border-ring bg-row-selected"
                        : "border-border bg-card hover:bg-muted"
                    }`}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-mono text-[13px] font-semibold text-foreground">
                        {p.name}
                      </span>
                      <input
                        type="radio"
                        name="profile"
                        value={p.name}
                        checked={selected}
                        onChange={() => setProfile(p.name)}
                      />
                    </div>
                    <span className="text-muted-foreground">{p.description}</span>
                    <span className="mt-1 font-mono text-xs text-muted-foreground">
                      {p.defaultCpu} · {p.defaultMemory} · :{p.defaultPort}
                    </span>
                  </label>
                );
              })}
            </div>
          </fieldset>

          {/* Step 2: Identity & Repository */}
          <div className="grid gap-3 border-t border-border pt-5">
            <h2 className="text-[15px] font-semibold text-foreground">
              2. Identity &amp; Repository
            </h2>
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="grid gap-1">
                <label htmlFor="sandbox-id-input" className="text-xs font-medium text-foreground">
                  Sandbox ID *
                </label>
                <input
                  id="sandbox-id-input"
                  type="text"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="test-project"
                  aria-invalid={errorMap.has("name")}
                  aria-describedby="sandbox-id-help"
                  className={`h-8 rounded-md border bg-card px-2.5 font-mono text-[13px] text-foreground ${
                    errorMap.has("name") ? "border-status-failed" : "border-input"
                  }`}
                />
                <p id="sandbox-id-help" className="text-xs text-muted-foreground">
                  Unique within your sandboxes. Display handle:{" "}
                  <span className="font-mono">alex/{name.trim() || "<sandbox-id>"}</span>
                </p>
                {errorMap.has("name") ? (
                  <p className="text-xs text-status-failed">{errorMap.get("name")}</p>
                ) : null}
              </div>

              <div className="grid gap-1">
                <label htmlFor="display-name-input" className="text-xs font-medium text-foreground">
                  Display Name (optional)
                </label>
                <input
                  id="display-name-input"
                  type="text"
                  value={displayName}
                  onChange={(e) => setDisplayName(e.target.value)}
                  placeholder="Payments API"
                  aria-invalid={errorMap.has("displayName")}
                  className={`h-8 rounded-md border bg-card px-2.5 text-sm text-foreground ${
                    errorMap.has("displayName") ? "border-status-failed" : "border-input"
                  }`}
                />
                {errorMap.has("displayName") ? (
                  <p className="text-xs text-status-failed">{errorMap.get("displayName")}</p>
                ) : null}
              </div>
            </div>

            <div className="grid gap-3 sm:grid-cols-[1fr_180px]">
              <div className="grid gap-1">
                <label htmlFor="repo-url-input" className="text-xs font-medium text-foreground">
                  GitHub Repository URL (optional)
                </label>
                <input
                  id="repo-url-input"
                  type="url"
                  value={repoURL}
                  onChange={(e) => setRepoURL(e.target.value)}
                  placeholder="https://github.com/org/repo.git"
                  aria-invalid={errorMap.has("repoURL")}
                  className={`h-8 rounded-md border bg-card px-2.5 font-mono text-[13px] text-foreground ${
                    errorMap.has("repoURL") ? "border-status-failed" : "border-input"
                  }`}
                />
                {errorMap.has("repoURL") ? (
                  <p className="text-xs text-status-failed">{errorMap.get("repoURL")}</p>
                ) : null}
              </div>
              <div className="grid gap-1">
                <label htmlFor="git-ref-input" className="text-xs font-medium text-foreground">
                  Git Ref
                </label>
                <input
                  id="git-ref-input"
                  type="text"
                  value={gitRef}
                  onChange={(e) => setGitRef(e.target.value)}
                  placeholder="main"
                  aria-invalid={errorMap.has("gitRef")}
                  className={`h-8 rounded-md border bg-card px-2.5 font-mono text-[13px] text-foreground ${
                    errorMap.has("gitRef") ? "border-status-failed" : "border-input"
                  }`}
                />
                {errorMap.has("gitRef") ? (
                  <p className="text-xs text-status-failed">{errorMap.get("gitRef")}</p>
                ) : null}
              </div>
            </div>
          </div>

          {/* Step 3: 4-Mode MCP Credentials */}
          <fieldset className="grid gap-2.5 border-t border-border pt-5">
            <legend className="text-[15px] font-semibold text-foreground">
              3. MCP Credentials (4-Mode Contract)
            </legend>
            <div className="grid gap-2">
              <label className="flex cursor-pointer items-start gap-2 rounded-md border border-border p-2.5 text-xs">
                <input
                  type="radio"
                  name="credMode"
                  checked={credMode === "none"}
                  onChange={() => setCredMode("none")}
                />
                <span>
                  <strong>No MCP credentials:</strong> Omit <code>spec.credentials</code> (launch plain sandbox without SecretStore setup).
                </span>
              </label>
              <label className="flex cursor-pointer items-start gap-2 rounded-md border border-border p-2.5 text-xs">
                <input
                  type="radio"
                  name="credMode"
                  checked={credMode === "reuse"}
                  onChange={() => setCredMode("reuse")}
                />
                <span>
                  <strong>Reuse stored credentials:</strong> Mount your existing Secret Manager entry (<code>secretRef: user-credentials</code>).
                </span>
              </label>
              <label className="flex cursor-not-allowed items-start gap-2 rounded-md border border-border p-2.5 text-xs opacity-60">
                <input type="radio" name="credMode" disabled />
                <span>
                  <strong>Existing backend path (v1alpha1 gated):</strong> Custom <code>backendPath</code> / OpenBao / Vault disabled until multi-backend lands.
                </span>
              </label>
              <label className="flex cursor-pointer items-start gap-2 rounded-md border border-border p-2.5 text-xs">
                <input
                  type="radio"
                  name="credMode"
                  checked={credMode === "write"}
                  onChange={() => setCredMode("write")}
                />
                <span>
                  <strong>Write new credentials:</strong> Versions <code>teams/&lt;team&gt;/users/&lt;hash&gt;/mcp</code> and replaces active stored credentials.
                </span>
              </label>
            </div>

            {credMode === "reuse" || credMode === "write" ? (
              <div className="grid gap-1">
                <label htmlFor="mcp-servers-input" className="text-xs font-medium text-foreground">
                  MCP Server Names (comma-separated DNS-1123 labels, max 16)
                </label>
                <input
                  id="mcp-servers-input"
                  type="text"
                  value={mcpServersText}
                  onChange={(e) => setMcpServersText(e.target.value)}
                  placeholder="github, linear"
                  className="h-8 rounded-md border border-input bg-card px-2.5 font-mono text-[13px] text-foreground"
                />
              </div>
            ) : null}

            {credMode === "write" ? (
              <div
                role="note"
                className="rounded-md border border-status-provisioning-border bg-status-provisioning-bg px-3 py-2 text-xs text-status-provisioning"
              >
                <strong>Write-only replacement warning:</strong> Submitting new MCP credentials replaces your entire stored credential set and cannot be read back in the browser.
              </div>
            ) : null}
          </fieldset>

          {/* Optional Presets Picker (Persona single-select, Skills & Guardrails multi-select) */}
          <fieldset className="grid gap-3 border-t border-border pt-5">
            <legend className="text-[15px] font-semibold text-foreground">
              4. Presets (Optional — Persona, Skills &amp; Guardrails)
            </legend>
            <p className="text-xs text-muted-foreground">
              Selected preset UUIDs are mounted read-only as a <code>PresetsReady</code> ConfigMap inside the sandbox.
            </p>
            <div className="grid gap-3 sm:grid-cols-3">
              <div className="grid gap-1.5 rounded-md border border-border bg-surface-chrome p-3">
                <label htmlFor="preset-persona-picker" className="text-xs font-semibold text-foreground">
                  Persona (single-select)
                </label>
                <select
                  id="preset-persona-picker"
                  value={selectedPersonaId}
                  onChange={(e) => setSelectedPersonaId(e.target.value)}
                  className="h-8 rounded-md border border-input bg-card px-2 text-xs text-foreground"
                >
                  <option value="">None</option>
                  {personaPresets.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </select>
              </div>

              <div className="grid gap-1.5 rounded-md border border-border bg-surface-chrome p-3">
                <span className="text-xs font-semibold text-foreground">
                  Skills (multi-select)
                </span>
                {skillPresets.length === 0 ? (
                  <span className="text-xs text-muted-foreground">No skills available</span>
                ) : (
                  <div className="grid gap-1">
                    {skillPresets.map((p) => (
                      <label
                        key={p.id}
                        className="flex cursor-pointer items-center gap-2 text-xs text-foreground"
                      >
                        <input
                          type="checkbox"
                          checked={selectedSkillIds.includes(p.id)}
                          onChange={() => togglePresetId(p.id, setSelectedSkillIds)}
                        />
                        <span className="truncate">{p.name}</span>
                      </label>
                    ))}
                  </div>
                )}
              </div>

              <div className="grid gap-1.5 rounded-md border border-border bg-surface-chrome p-3">
                <span className="text-xs font-semibold text-foreground">
                  Guardrails (multi-select)
                </span>
                {guardrailPresets.length === 0 ? (
                  <span className="text-xs text-muted-foreground">No guardrails available</span>
                ) : (
                  <div className="grid gap-1">
                    {guardrailPresets.map((p) => (
                      <label
                        key={p.id}
                        className="flex cursor-pointer items-center gap-2 text-xs text-foreground"
                      >
                        <input
                          type="checkbox"
                          checked={selectedGuardrailIds.includes(p.id)}
                          onChange={() => togglePresetId(p.id, setSelectedGuardrailIds)}
                        />
                        <span className="truncate">{p.name}</span>
                      </label>
                    ))}
                  </div>
                )}
              </div>
            </div>
          </fieldset>

          {/* Step 5: Progressive Disclosure Advanced Overrides */}
          <div className="border-t border-border pt-5">
            <button
              type="button"
              onClick={() => setShowAdvanced((v) => !v)}
              aria-expanded={showAdvanced}
              className="inline-flex cursor-pointer items-center gap-1.5 text-[15px] font-semibold text-foreground"
            >
              {showAdvanced ? (
                <ChevronDown className="h-4 w-4" aria-hidden="true" />
              ) : (
                <ChevronRight className="h-4 w-4" aria-hidden="true" />
              )}
              <span>5. Lifecycle Policies &amp; Resource Overrides</span>
            </button>

            {showAdvanced ? (
              <div className="mt-4 grid gap-3 sm:grid-cols-2">
                <div className="grid gap-1">
                  <label htmlFor="failed-pod-policy" className="text-xs font-medium">
                    Failed Pod Policy
                  </label>
                  <select
                    id="failed-pod-policy"
                    value={failedPodPolicy}
                    onChange={(e) => setFailedPodPolicy(e.target.value as "Recreate" | "Retain")}
                    className="h-8 rounded-md border border-input bg-card px-2 text-xs"
                  >
                    <option value="Recreate">Recreate (default)</option>
                    <option value="Retain">Retain (keep failed pod for debugging)</option>
                  </select>
                </div>
                <div className="grid gap-1">
                  <label htmlFor="deletion-policy" className="text-xs font-medium">
                    Deletion Policy (at shutdownTime)
                  </label>
                  <select
                    id="deletion-policy"
                    value={deletionPolicy}
                    onChange={(e) => setDeletionPolicy(e.target.value as "Delete" | "Retain")}
                    className="h-8 rounded-md border border-input bg-card px-2 text-xs"
                  >
                    <option value="Delete">Delete workspace PVC (default)</option>
                    <option value="Retain">Retain workspace PVC</option>
                  </select>
                </div>
                <div className="grid gap-1">
                  <label htmlFor="cpu-input" className="text-xs font-medium">
                    CPU (max 4 in v1alpha1)
                  </label>
                  <input
                    id="cpu-input"
                    type="number"
                    step="0.5"
                    value={cpu}
                    onChange={(e) => setCpu(e.target.value)}
                    className="h-8 rounded-md border border-input bg-card px-2.5 font-mono text-[13px]"
                  />
                </div>
                <div className="grid gap-1">
                  <label htmlFor="memory-input" className="text-xs font-medium">
                    Memory Gi (max 8Gi in v1alpha1)
                  </label>
                  <input
                    id="memory-input"
                    type="number"
                    step="1"
                    value={memoryGi}
                    onChange={(e) => setMemoryGi(e.target.value)}
                    className="h-8 rounded-md border border-input bg-card px-2.5 font-mono text-[13px]"
                  />
                </div>
                <div className="grid gap-1 sm:col-span-2">
                  <label htmlFor="ports-input" className="text-xs font-medium">
                    Extra Ports (1024–65535, comma-separated, max 32)
                  </label>
                  <input
                    id="ports-input"
                    type="text"
                    value={portsText}
                    onChange={(e) => setPortsText(e.target.value)}
                    placeholder="8080, 3000"
                    className="h-8 rounded-md border border-input bg-card px-2.5 font-mono text-[13px]"
                  />
                </div>
                <div className="grid gap-1 sm:col-span-2">
                  <label htmlFor="env-input" className="text-xs font-medium">
                    Environment Variables (KEY=VALUE per line; ANTHROPIC_, OPENAI_, FUBOTIC_, AGENTFARM_ forbidden)
                  </label>
                  <textarea
                    id="env-input"
                    rows={3}
                    value={envText}
                    onChange={(e) => setEnvText(e.target.value)}
                    placeholder="IS_SANDBOX=1"
                    className="rounded-md border border-input bg-card p-2 font-mono text-[13px]"
                  />
                </div>
              </div>
            ) : null}
          </div>
        </div>

        {/* Live Summary Sidebar */}
        <aside className="flex flex-col gap-4 self-start rounded-lg border border-border bg-surface-chrome p-4">
          <h2 className="text-sm font-semibold text-foreground">Launch Summary</h2>
          <dl className="grid gap-2 text-xs">
            <div className="flex justify-between gap-2">
              <dt className="text-muted-foreground">Sandbox ID</dt>
              <dd className="font-mono text-foreground">{name.trim() || "—"}</dd>
            </div>
            <div className="flex justify-between gap-2">
              <dt className="text-muted-foreground">Scoped Handle</dt>
              <dd className="font-mono text-foreground">
                {name.trim() ? `alex/${name.trim()}` : "—"}
              </dd>
            </div>
            <div className="flex justify-between gap-2">
              <dt className="text-muted-foreground">Profile</dt>
              <dd className="font-mono text-foreground">{profile}</dd>
            </div>
            <div className="flex justify-between gap-2">
              <dt className="text-muted-foreground">Credentials</dt>
              <dd className="font-mono text-foreground">{credMode}</dd>
            </div>
            <div className="flex justify-between gap-2">
              <dt className="text-muted-foreground">Presets</dt>
              <dd className="font-mono tabular-nums text-foreground">
                {selectedPresetsCount > 0 ? `${selectedPresetsCount} selected` : "None"}
              </dd>
            </div>
            <div className="flex justify-between gap-2">
              <dt className="text-muted-foreground">Auto-delete TTL</dt>
              <dd className="font-mono text-foreground">72h ({deletionPolicy})</dd>
            </div>
          </dl>
          <p className="text-xs text-muted-foreground">
            Sandbox ID acts as the client-supplied idempotency key so retries never create duplicate sandboxes.
          </p>
          {/* Submit button is NEVER pre-disabled on validity; locks only while in flight */}
          <button
            type="submit"
            disabled={isSubmitting}
            className="inline-flex h-9 w-full cursor-pointer items-center justify-center rounded-md bg-primary px-3 text-[13px] font-medium text-primary-foreground hover:bg-primary-hover disabled:cursor-not-allowed disabled:opacity-60"
          >
            {isSubmitting ? "Creating Sandbox…" : "Create Sandbox"}
          </button>
        </aside>
      </form>
    </section>
  );
}
