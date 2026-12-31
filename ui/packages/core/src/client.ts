import type { Sandbox } from "./types.ts";
import type { CreateSandboxInput } from "./validation.ts";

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
  lastUsed: string;
}

export interface CreateApiKeyResult {
  key: ApiKeySummary;
  /** Shown once in UI; never persisted in browser storage. */
  secret: string;
}

export interface MintTokenApiResponse {
  token: string;
  expiresAtUnix: number;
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
 * Typed HTTP/JSON client aligned with cmd/sandbox-controlplane routes
 * (/v1/sandboxes, /v1/sandboxes/resume, /v1/sandboxes/suspend, /v1/tokens/mint, /v1/profiles).
 */
export class ControlPlaneClient {
  private readonly baseUrl: string;
  private readonly getAuthHeader?: () => string | undefined;

  constructor(options: ControlPlaneClientOptions = {}) {
    this.baseUrl = (options.baseUrl ?? "").replace(/\/$/, "");
    this.getAuthHeader = options.getAuthHeader;
  }

  private async request<T>(path: string, init?: RequestInit): Promise<T> {
    const headers: Record<string, string> = {
      "Content-Type": "application/json",
    };
    const auth = this.getAuthHeader?.();
    if (auth) headers.Authorization = auth;

    const resp = await fetch(`${this.baseUrl}${path}`, {
      credentials: "same-origin",
      ...init,
      headers: {
        ...headers,
        ...(init?.headers as Record<string, string> | undefined),
      },
    });
    if (!resp.ok) {
      let detail = `HTTP ${resp.status}`;
      try {
        const body = (await resp.json()) as { error?: string };
        if (body.error) detail = body.error;
      } catch {
        // ignore JSON parse failure on non-JSON errors
      }
      throw new Error(detail);
    }
    return (await resp.json()) as T;
  }

  listSandboxes(): Promise<{ sandboxes: Sandbox[] }> {
    return this.request("/v1/sandboxes", { method: "GET" });
  }

  listProfiles(): Promise<{ profiles: ProfileSummary[] }> {
    return this.request("/v1/profiles", { method: "GET" });
  }

  createSandbox(input: CreateSandboxInput): Promise<{
    namespace: string;
    kennelName: string;
    token: string;
    expiresAtUnix: number;
  }> {
    return this.request("/v1/sandboxes", {
      method: "POST",
      body: JSON.stringify({
        profile: input.profile,
        name: input.name,
        repoURL: input.repoURL || undefined,
        gitRef: input.gitRef || undefined,
        mcpServerNames: input.mcpServerNames?.length ? input.mcpServerNames : undefined,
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

  deleteSandbox(namespace: string, kennelName: string): Promise<{ status: string }> {
    return this.request(
      `/v1/sandboxes/${encodeURIComponent(kennelName)}?namespace=${encodeURIComponent(namespace)}`,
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
}
