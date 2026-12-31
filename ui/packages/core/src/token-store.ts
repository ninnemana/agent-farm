/**
 * Strictly in-memory Scoped-Token v2 store.
 * Zero persistence in localStorage, sessionStorage, or cookies.
 */

export interface MintedToken {
  token: string;
  namespace: string;
  sandboxId: string;
  launchPort: number;
  expiresAtUnix: number;
  scope: "browser-session" | "route-scoped";
  browserURL?: string;
}

class InMemoryTokenStore {
  private readonly tokens = new Map<string, MintedToken>();

  private key(namespace: string, sandboxId: string): string {
    return `${namespace}/${sandboxId}`;
  }

  get(namespace: string, sandboxId: string): MintedToken | undefined {
    const entry = this.tokens.get(this.key(namespace, sandboxId));
    if (!entry) return undefined;
    if (entry.expiresAtUnix * 1000 <= Date.now()) {
      this.tokens.delete(this.key(namespace, sandboxId));
      return undefined;
    }
    return entry;
  }

  set(entry: MintedToken): void {
    this.tokens.set(this.key(entry.namespace, entry.sandboxId), entry);
  }

  clear(namespace: string, sandboxId: string): void {
    this.tokens.delete(this.key(namespace, sandboxId));
  }

  clearAll(): void {
    this.tokens.clear();
  }
}

export const tokenStore = new InMemoryTokenStore();

/**
 * Browser ?token= cookie bootstrap MUST call MintToken(port=0, method="", path="").
 * Launch port only formats the router URL: /sandbox/<namespace>/<sandboxId>/<port>/?token=...
 */
export function buildBrowserBootstrapUrl(
  routerBaseUrl: string,
  token: MintedToken
): string {
  const base = routerBaseUrl.replace(/\/$/, "");
  return `${base}/sandbox/${token.namespace}/${token.sandboxId}/${token.launchPort}/?token=${encodeURIComponent(token.token)}`;
}
