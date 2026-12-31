import type { ConditionStatus, KennelCondition, RawKennelPhase, Sandbox } from "./types.ts";
import type { CreateSandboxInput } from "./validation.ts";

export const CSRF_COOKIE_NAME = "agentfarm_csrf";
export const CSRF_HEADER_NAME = "X-AgentFarm-CSRF";

const MUTATING_METHODS = new Set(["POST", "PUT", "PATCH", "DELETE"]);

/**
 * Thrown whenever a /v1/* control-plane call returns HTTP 401.
 * Callers MUST surface the Session Expired banner and never swallow this into demo mode.
 */
export class SessionExpiredError extends Error {
  readonly status = 401 as const;

  constructor(message = "Session expired. Please sign in again.") {
    super(message);
    this.name = "SessionExpiredError";
  }
}

/**
 * Thrown when a response is not valid JSON (for example, Vite dev HTML fallback or a proxy 404).
 */
export class NonJsonResponseError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.name = "NonJsonResponseError";
    this.status = status;
  }
}

/**
 * Thrown for non-401 JSON API errors returned by sandbox-controlplane.
 */
export class ControlPlaneApiError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.name = "ControlPlaneApiError";
    this.status = status;
  }
}

export function isOfflineFallbackError(err: unknown): boolean {
  if (err instanceof SessionExpiredError) return false;
  if (err instanceof NonJsonResponseError) return true;
  if (err instanceof TypeError) return true;
  if (
    err instanceof ControlPlaneApiError &&
    (err.status === 502 || err.status === 503 || err.status === 504)
  ) {
    return true;
  }
  return false;
}

export function readCookie(name: string): string | undefined {
  if (typeof document === "undefined" || typeof document.cookie !== "string") {
    return undefined;
  }
  const prefix = `${name}=`;
  for (const part of document.cookie.split(";")) {
    const trimmed = part.trim();
    if (trimmed.startsWith(prefix)) {
      const raw = trimmed.slice(prefix.length);
      try {
        return decodeURIComponent(raw);
      } catch {
        return raw;
      }
    }
  }
  return undefined;
}

export interface ProfileSummary {
  name: string;
  description: string;
  defaultCpu: string;
  defaultMemory: string;
  defaultPort: number;
}

export interface ApiKeySummary {
  id: string;
  name: string;
  prefix: string;
  createdAt: string;
  lastUsed?: string;
}

export interface CreateApiKeyResult {
  key: ApiKeySummary;
  /** Shown once in UI; never persisted in browser storage. */
  secret: string;
}

export interface CreateSandboxResponse {
  namespace: string;
  kennelName: string;
  token: string;
  expiresAtUnix: number;
  phase?: string;
  apiURL?: string;
  browserURL?: string;
}

export interface DeleteSandboxResponse {
  status: string;
  impactedResources?: string[];
}

export interface MintTokenApiResponse {
  token: string;
  expiresAtUnix: number;
  browserURL?: string;
}

export interface UserMeResponse {
  name: string;
  namespace: string;
  subject: string;
  email: string;
  team?: string;
  displayName?: string;
  conditions?: BackendConditionSummary[];
}

export interface OnboardUserResponse {
  name: string;
  namespace: string;
  subject: string;
  email: string;
  team?: string;
  displayName?: string;
}

export interface SetUserCredentialsRequest {
  projectID: string;
  credentialsJSON: string;
}

export interface SetUserCredentialsResponse {
  status: string;
}

export interface WriteMCPCredentialsRequest {
  credentials: Record<string, string>;
}

export interface WriteMCPCredentialsResponse {
  status: string;
  backendPath: string;
}

export interface BackendConditionSummary {
  type: string;
  status: string;
  reason: string;
  message?: string;
  lastTransitionTime?: string;
  observedGeneration?: number;
}

export interface BackendSandboxSummary {
  name: string;
  namespace: string;
  profile: string;
  owner: string;
  displayName?: string;
  repoURL?: string;
  gitRef?: string;
  operatingMode: string;
  phase: string;
  apiURL?: string;
  gatewayKeyRef?: string;
  expiresAt?: string;
  deletionTimestamp?: string;
  generation: number;
  conditions?: BackendConditionSummary[];
}

export interface StreamChatOptions {
  namespace?: string;
  signal?: AbortSignal;
  onChunk: (text: string) => void;
}

export type PresetKind = "persona" | "skill" | "guardrail";
export type PresetScope = "personal" | "team" | "builtin";

export interface PresetSummary {
  id: string;
  kind: PresetKind;
  name: string;
  description: string;
  scope: PresetScope;
  owner?: string;
  team?: string;
  builtIn?: boolean;
  updatedAt: string;
}

export interface PresetDetail extends PresetSummary {
  content: string;
}

export interface CreatePresetInput {
  kind: PresetKind;
  name: string;
  description?: string;
  scope?: "personal" | "team";
  content: string;
}

export type UpdatePresetInput = CreatePresetInput;

export interface QuotaSummary {
  used: number;
  active: number;
  terminating: number;
  limit: number;
}

export interface StuckDependencySummary {
  dependency: string;
  count: number;
}

export interface ReconcileEvent {
  timestamp: string;
  namespace: string;
  sandboxName: string;
  reason: string;
  message: string;
  requestID?: string;
  source: string;
}

export interface ActivitySummaryResponse {
  scope: string;
  quota: QuotaSummary;
  stuckDependencies: StuckDependencySummary[];
  events: ReconcileEvent[];
  generatedAt: string;
}

export interface RequestLookupResponse {
  requestID: string;
  otelTraceURL?: string;
  events: ReconcileEvent[];
}

export interface TeamSummary {
  name: string;
  members: string[];
  leadGroups: string[];
  budgetNotes?: string;
  updatedAt?: string;
}

export interface UpdateTeamInput {
  members: string[];
  leadGroups: string[];
  budgetNotes?: string;
}

export interface AdminUserSummary {
  name: string;
  email: string;
  displayName?: string;
  team?: string;
  namespace: string;
  conditions?: BackendConditionSummary[];
  activeSandboxes: number;
  terminatingSandboxes: number;
  terminatingSeconds: number;
  blockingKennels?: string[];
  blockingFinalizers?: string[];
}

export interface DeleteUserResponse {
  status: string;
  namespace: string;
  impactedResources: string[];
}

export interface ForceDeleteUserResponse {
  status: string;
  namespace: string;
  orphanedResources: string[];
  auditEventRef: string;
}

export interface CurrentUserResponse {
  name: string;
  namespace: string;
  subject: string;
  email: string;
  team?: string;
  displayName?: string;
  conditions?: BackendConditionSummary[];
  isAdmin: boolean;
}

export interface AuthMeResponse {
  authenticated: boolean;
  caller: {
    subject: string;
    email?: string;
    team?: string;
    displayName?: string;
    groups?: string[];
  };
  isAdmin?: boolean;
}

function isBackendSandboxSummary(value: BackendSandboxSummary | Sandbox): value is BackendSandboxSummary {
  return !("id" in value) && "name" in value;
}

function formatRepoDisplay(repoURL?: string, gitRef?: string): string {
  if (!repoURL) return "—";
  const short = repoURL.replace(/^https:\/\/github\.com\//, "").replace(/\.git$/, "");
  return `${short}@${gitRef || "main"}`;
}

function formatExpiresIn(expiresAt?: string): { label: string; urgent: boolean } {
  if (!expiresAt) return { label: "—", urgent: false };
  const ms = Date.parse(expiresAt) - Date.now();
  if (Number.isNaN(ms)) return { label: expiresAt, urgent: false };
  if (ms <= 0) return { label: "expired", urgent: true };
  const totalMinutes = Math.floor(ms / 60000);
  const hours = Math.floor(totalMinutes / 60);
  const days = Math.floor(hours / 24);
  if (days > 0) return { label: `${days}d ${hours % 24}h`, urgent: false };
  if (hours > 0) return { label: `${hours}h`, urgent: hours < 6 };
  return { label: `${Math.max(1, totalMinutes)}m`, urgent: true };
}

function normalizeConditionStatus(status: string): ConditionStatus {
  if (status === "True" || status === "False" || status === "Unknown") return status;
  return "Unknown";
}

function normalizeRawPhase(phase: string): RawKennelPhase {
  switch (phase) {
    case "Pending":
    case "Provisioning":
    case "Ready":
    case "Suspended":
    case "Failed":
    case "Deleting":
      return phase;
    default:
      return "Pending";
  }
}

export function mapSandboxSummary(raw: BackendSandboxSummary | Sandbox): Sandbox {
  if (!isBackendSandboxSummary(raw)) {
    return raw;
  }
  const expires = formatExpiresIn(raw.expiresAt);
  const conditions: KennelCondition[] = (raw.conditions ?? []).map((c) => ({
    type: c.type,
    label: c.message || c.reason || c.type,
    status: normalizeConditionStatus(c.status),
    reason: c.reason,
    message: c.message,
    lastTransitionTime: c.lastTransitionTime ?? "",
    observedGeneration: c.observedGeneration,
  }));
  const readyCond = conditions.find((c) => c.type === "Ready");
  const ownerHandle = raw.owner ? raw.owner.split("@")[0] || raw.owner : raw.namespace;

  return {
    id: raw.name,
    displayName: raw.displayName,
    ownerHandle,
    namespace: raw.namespace,
    profile: raw.profile,
    rawPhase: normalizeRawPhase(raw.phase),
    deletionTimestamp: raw.deletionTimestamp,
    repoDisplay: formatRepoDisplay(raw.repoURL, raw.gitRef),
    expiresIn: expires.label,
    expiresUrgent: expires.urgent,
    requestId: raw.name,
    gatewayKeyRef: raw.gatewayKeyRef || "Pending",
    resourcesSummary: raw.operatingMode || "Running",
    generation: raw.generation,
    observedGeneration: readyCond?.observedGeneration,
    conditions,
  };
}

export const DEFAULT_PROFILES: ProfileSummary[] = [
  {
    name: "terminal",
    description: "General Go/Node/Python engineering sandbox with ttyd & OpenSSH.",
    defaultCpu: "4 CPU",
    defaultMemory: "8Gi",
    defaultPort: 7681,
  },
  {
    name: "claude-swe",
    description: "Pre-wired coding agent container with Git, Ripgrep, and SWE MCP.",
    defaultCpu: "4 CPU",
    defaultMemory: "8Gi",
    defaultPort: 7681,
  },
  {
    name: "python-ml",
    description: "Python 3.13 + PyTorch/uv workspace for data evaluation tasks.",
    defaultCpu: "4 CPU",
    defaultMemory: "8Gi",
    defaultPort: 8888,
  },
];

export const INITIAL_API_KEYS: ApiKeySummary[] = [
  {
    id: "key-local-zed",
    name: "Zed Desktop (MacBook Pro)",
    prefix: "af_k_9f2a…",
    createdAt: "2026-12-12",
    lastUsed: "14m ago",
  },
  {
    id: "key-ci-eval",
    name: "CI Nightly Eval",
    prefix: "af_k_4c1d…",
    createdAt: "2026-12-01",
    lastUsed: "2d ago",
  },
];

export interface ControlPlaneClientOptions {
  baseUrl?: string;
  getAuthHeader?: () => string | undefined;
}

/**
 * Typed HTTP/JSON client aligned with cmd/sandbox-controlplane routes:
 * - /v1/users/me, /v1/users/onboard, /v1/users/credentials, /v1/users/credentials/mcp
 * - /v1/sandboxes, /v1/sandboxes/resume, /v1/sandboxes/suspend, /v1/sandboxes/{name}
 * - /v1/sandboxes/{name}/chat (SSE)
 * - /v1/tokens/mint, /v1/profiles, /v1/keys, /v1/keys/{id}
 */
export class ControlPlaneClient {
  private readonly baseUrl: string;
  private readonly getAuthHeader?: () => string | undefined;

  constructor(options: ControlPlaneClientOptions = {}) {
    this.baseUrl = (options.baseUrl ?? "").replace(/\/$/, "");
    this.getAuthHeader = options.getAuthHeader;
  }

  private buildHeaders(method: string, extra?: Record<string, string>): Record<string, string> {
    const headers: Record<string, string> = {
      "Content-Type": "application/json",
    };
    const auth = this.getAuthHeader?.();
    if (auth) {
      headers.Authorization = auth;
    }
    if (MUTATING_METHODS.has(method.toUpperCase())) {
      const csrf = readCookie(CSRF_COOKIE_NAME);
      if (csrf) {
        headers[CSRF_HEADER_NAME] = csrf;
      }
    }
    return {
      ...headers,
      ...extra,
    };
  }

  private async request<T>(path: string, init?: RequestInit): Promise<T> {
    const method = (init?.method ?? "GET").toUpperCase();
    const extraHeaders = init?.headers as Record<string, string> | undefined;

    const resp = await fetch(`${this.baseUrl}${path}`, {
      credentials: "same-origin",
      ...init,
      method,
      headers: this.buildHeaders(method, extraHeaders),
    });

    if (resp.status === 401) {
      let detail = "Session expired. Please sign in again.";
      try {
        const body = (await resp.json()) as { error?: string };
        if (body.error) detail = body.error;
      } catch {
        // use default session expired message
      }
      throw new SessionExpiredError(detail);
    }

    const contentType = resp.headers?.get?.("content-type") ?? "";
    const hasJsonContentType = contentType.toLowerCase().includes("application/json");

    if (!resp.ok) {
      let detail = `HTTP ${resp.status}`;
      if (hasJsonContentType || !contentType) {
        try {
          const body = (await resp.json()) as { error?: string };
          if (body.error) detail = body.error;
          throw new ControlPlaneApiError(resp.status, detail);
        } catch (err) {
          if (err instanceof ControlPlaneApiError) throw err;
          throw new NonJsonResponseError(resp.status, detail);
        }
      }
      throw new NonJsonResponseError(resp.status, detail);
    }

    if (contentType && !hasJsonContentType) {
      throw new NonJsonResponseError(
        resp.status,
        `Expected JSON response from ${path}, got ${contentType}`
      );
    }

    try {
      return (await resp.json()) as T;
    } catch {
      throw new NonJsonResponseError(resp.status, `Invalid JSON response from ${path}`);
    }
  }

  getMe(): Promise<UserMeResponse> {
    return this.request("/v1/users/me", { method: "GET" });
  }

  onboardUser(): Promise<OnboardUserResponse> {
    return this.request("/v1/users/onboard", {
      method: "POST",
      body: JSON.stringify({}),
    });
  }

  setUserCredentials(
    projectID: string,
    credentialsJSON: string
  ): Promise<SetUserCredentialsResponse> {
    const payload: SetUserCredentialsRequest = { projectID, credentialsJSON };
    return this.request("/v1/users/credentials", {
      method: "POST",
      body: JSON.stringify(payload),
    });
  }

  writeMCPCredentials(
    credentials: Record<string, string>
  ): Promise<WriteMCPCredentialsResponse> {
    const payload: WriteMCPCredentialsRequest = { credentials };
    return this.request("/v1/users/credentials/mcp", {
      method: "POST",
      body: JSON.stringify(payload),
    });
  }

  async listSandboxes(): Promise<{ sandboxes: Sandbox[] }> {
    const res = await this.request<{ sandboxes: Array<BackendSandboxSummary | Sandbox> }>(
      "/v1/sandboxes",
      { method: "GET" }
    );
    return {
      sandboxes: (res.sandboxes ?? []).map(mapSandboxSummary),
    };
  }

  listProfiles(): Promise<{ profiles: ProfileSummary[] }> {
    return this.request("/v1/profiles", { method: "GET" });
  }

  listApiKeys(): Promise<{ keys: ApiKeySummary[] }> {
    return this.request("/v1/keys", { method: "GET" });
  }

  createApiKey(name: string): Promise<CreateApiKeyResult> {
    return this.request("/v1/keys", {
      method: "POST",
      body: JSON.stringify({ name }),
    });
  }

  deleteApiKey(id: string): Promise<{ status: string }> {
    return this.request(`/v1/keys/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  }

  createSandbox(input: CreateSandboxInput): Promise<CreateSandboxResponse> {
    const overrides = input.overrides
      ? {
          cpu: input.overrides.cpu,
          memoryGi: input.overrides.memoryGi,
          ports: input.overrides.ports?.length ? input.overrides.ports : undefined,
          env:
            input.overrides.env && Object.keys(input.overrides.env).length > 0
              ? input.overrides.env
              : undefined,
        }
      : undefined;
    const hasOverrides =
      overrides &&
      (overrides.cpu !== undefined ||
        overrides.memoryGi !== undefined ||
        overrides.ports !== undefined ||
        overrides.env !== undefined);

    return this.request("/v1/sandboxes", {
      method: "POST",
      body: JSON.stringify({
        profile: input.profile,
        name: input.name,
        displayName: input.displayName || undefined,
        requestID: input.requestID || undefined,
        repoURL: input.repoURL || undefined,
        gitRef: input.gitRef || undefined,
        mcpServerNames: input.mcpServerNames?.length ? input.mcpServerNames : undefined,
        presets: input.presets?.length ? input.presets : undefined,
        failedPodPolicy: input.failedPodPolicy || undefined,
        deletionPolicy: input.deletionPolicy || undefined,
        shutdownTime: input.shutdownTime || undefined,
        overrides: hasOverrides ? overrides : undefined,
      }),
    });
  }

  resumeSandbox(namespace: string, kennelName: string): Promise<MintTokenApiResponse> {
    return this.request("/v1/sandboxes/resume", {
      method: "POST",
      body: JSON.stringify({ namespace, kennelName }),
    });
  }

  suspendSandbox(namespace: string, kennelName: string): Promise<{ status: string }> {
    return this.request("/v1/sandboxes/suspend", {
      method: "POST",
      body: JSON.stringify({ namespace, kennelName }),
    });
  }

  deleteSandbox(
    namespace: string,
    kennelName: string,
    options?: { dryRun?: boolean }
  ): Promise<DeleteSandboxResponse> {
    const params = new URLSearchParams({ namespace });
    if (options?.dryRun !== undefined) {
      params.set("dryRun", options.dryRun ? "true" : "false");
    }
    return this.request(
      `/v1/sandboxes/${encodeURIComponent(kennelName)}?${params.toString()}`,
      { method: "DELETE" }
    );
  }

  mintToken(params: {
    namespace: string;
    kennelName: string;
    port?: number;
    method?: string;
    path?: string;
  }): Promise<MintTokenApiResponse> {
    return this.request("/v1/tokens/mint", {
      method: "POST",
      body: JSON.stringify(params),
    });
  }

  getCurrentUser(): Promise<CurrentUserResponse> {
    return this.request("/v1/users/me", { method: "GET" });
  }

  getAuthMe(): Promise<AuthMeResponse> {
    return this.request("/auth/me", { method: "GET" });
  }

  listPresets(filters?: {
    kind?: PresetKind;
    scope?: PresetScope;
  }): Promise<{ presets: PresetSummary[] }> {
    const params = new URLSearchParams();
    if (filters?.kind) params.set("kind", filters.kind);
    if (filters?.scope) params.set("scope", filters.scope);
    const qs = params.toString();
    return this.request(`/v1/presets${qs ? `?${qs}` : ""}`, { method: "GET" });
  }

  getPreset(id: string): Promise<{ preset: PresetDetail }> {
    return this.request(`/v1/presets/${encodeURIComponent(id)}`, { method: "GET" });
  }

  createPreset(input: CreatePresetInput): Promise<{ preset: PresetDetail }> {
    return this.request("/v1/presets", {
      method: "POST",
      body: JSON.stringify(input),
    });
  }

  updatePreset(id: string, input: UpdatePresetInput): Promise<{ preset: PresetDetail }> {
    return this.request(`/v1/presets/${encodeURIComponent(id)}`, {
      method: "PUT",
      body: JSON.stringify(input),
    });
  }

  deletePreset(id: string): Promise<{ status: string }> {
    return this.request(`/v1/presets/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  }

  getActivitySummary(): Promise<ActivitySummaryResponse> {
    return this.request("/v1/health/activity", { method: "GET" });
  }

  lookupRequestID(requestID: string): Promise<RequestLookupResponse> {
    return this.request(`/v1/health/requests/${encodeURIComponent(requestID)}`, {
      method: "GET",
    });
  }

  listAdminTeams(): Promise<{ teams: TeamSummary[] }> {
    return this.request("/v1/admin/teams", { method: "GET" });
  }

  updateAdminTeam(name: string, input: UpdateTeamInput): Promise<{ team: TeamSummary }> {
    return this.request(`/v1/admin/teams/${encodeURIComponent(name)}`, {
      method: "PUT",
      body: JSON.stringify(input),
    });
  }

  listAdminUsers(): Promise<{ users: AdminUserSummary[] }> {
    return this.request("/v1/admin/users", { method: "GET" });
  }

  deleteAdminUser(
    namespace: string,
    options?: { dryRun?: boolean }
  ): Promise<DeleteUserResponse> {
    const params = new URLSearchParams();
    if (options?.dryRun !== undefined) {
      params.set("dryRun", options.dryRun ? "true" : "false");
    }
    const qs = params.toString();
    return this.request(
      `/v1/admin/users/${encodeURIComponent(namespace)}${qs ? `?${qs}` : ""}`,
      { method: "DELETE" }
    );
  }

  forceDeleteAdminUser(
    namespace: string,
    acknowledgeOrphans: boolean
  ): Promise<ForceDeleteUserResponse> {
    return this.request(
      `/v1/admin/users/${encodeURIComponent(namespace)}/force-delete`,
      {
        method: "POST",
        body: JSON.stringify({ acknowledgeOrphans }),
      }
    );
  }

  async streamChat(
    kennelName: string,
    message: string,
    options: StreamChatOptions
  ): Promise<void> {
    const resp = await fetch(
      `${this.baseUrl}/v1/sandboxes/${encodeURIComponent(kennelName)}/chat`,
      {
        method: "POST",
        credentials: "same-origin",
        signal: options.signal,
        headers: this.buildHeaders("POST", {
          Accept: "text/event-stream",
        }),
        body: JSON.stringify({
          namespace: options.namespace || undefined,
          message,
        }),
      }
    );

    if (resp.status === 401) {
      let detail = "Session expired. Please sign in again.";
      try {
        const body = (await resp.json()) as { error?: string };
        if (body.error) detail = body.error;
      } catch {
        // use default message
      }
      throw new SessionExpiredError(detail);
    }

    if (!resp.ok) {
      let detail = `HTTP ${resp.status}`;
      try {
        const body = (await resp.json()) as { error?: string };
        if (body.error) detail = body.error;
      } catch {
        // ignore parse failure on non-JSON errors
      }
      throw new ControlPlaneApiError(resp.status, detail);
    }

    if (!resp.body) {
      throw new Error("Chat response stream is unavailable.");
    }

    const reader = resp.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";

    const processFrame = (rawFrame: string): "done" | "continue" => {
      let eventName = "message";
      const dataLines: string[] = [];

      for (const line of rawFrame.split("\n")) {
        if (!line || line.startsWith(":")) continue;
        if (line.startsWith("event:")) {
          eventName = line.slice("event:".length).trim();
        } else if (line.startsWith("data:")) {
          dataLines.push(line.slice("data:".length).trimStart());
        }
      }

      if (dataLines.length === 0) return "continue";
      const rawData = dataLines.join("\n");

      if (eventName === "chunk") {
        const parsed = JSON.parse(rawData) as { text?: string };
        if (typeof parsed.text === "string" && parsed.text.length > 0) {
          options.onChunk(parsed.text);
        }
        return "continue";
      }

      if (eventName === "done") {
        return "done";
      }

      if (eventName === "error") {
        let errMsg = "Chat stream failed";
        try {
          const parsed = JSON.parse(rawData) as { error?: string };
          if (parsed.error) errMsg = parsed.error;
        } catch {
          if (rawData) errMsg = rawData;
        }
        throw new Error(errMsg);
      }

      return "continue";
    };

    let streamDone = false;
    try {
      while (true) {
        const { value, done } = await reader.read();
        if (done) {
          streamDone = true;
          break;
        }
        buffer = (buffer + decoder.decode(value, { stream: true })).replace(/\r\n/g, "\n");

        let boundary = buffer.indexOf("\n\n");
        while (boundary !== -1) {
          const frame = buffer.slice(0, boundary);
          buffer = buffer.slice(boundary + 2);
          if (processFrame(frame) === "done") {
            streamDone = true;
            await reader.cancel().catch(() => {});
            return;
          }
          boundary = buffer.indexOf("\n\n");
        }
      }

      buffer = (buffer + decoder.decode()).replace(/\r\n/g, "\n");
      if (buffer.trim()) {
        processFrame(buffer);
      }
    } finally {
      if (!streamDone) {
        await reader.cancel().catch(() => {});
      }
      reader.releaseLock();
    }
  }
}
