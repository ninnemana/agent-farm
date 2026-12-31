import { FULL_USER_NAMESPACE } from "@agent-farm/core";
import { AlertTriangle, Copy, KeyRound, Monitor, Moon, Sun } from "lucide-react";
import { useState } from "react";

export type ThemePreference = "system" | "light" | "dark";

interface SettingsViewProps {
  quotaUsed: number;
  terminatingCount: number;
  quotaLimit: number;
  themePref: ThemePreference;
  onThemeChange: (pref: ThemePreference) => void;
  onOpenOnboarding: () => void;
  onNotify: (message: string, tone?: "info" | "error") => void;
}

export function SettingsView({
  quotaUsed,
  terminatingCount,
  quotaLimit,
  themePref,
  onThemeChange,
  onOpenOnboarding,
  onNotify,
}: SettingsViewProps) {
  const [backend, setBackend] = useState<"secret-manager" | "openbao" | "vault">("secret-manager");
  const [backendUrl, setBackendUrl] = useState("https://secretmanager.googleapis.com");
  const [secretName, setSecretName] = useState("user-credentials");
  const [saving, setSaving] = useState(false);

  const copyNamespace = async () => {
    try {
      await navigator.clipboard.writeText(FULL_USER_NAMESPACE);
      onNotify(`Copied namespace ${FULL_USER_NAMESPACE}`);
    } catch {
      onNotify("Clipboard unavailable; select and copy the namespace manually", "error");
    }
  };

  const handleSaveCredentials = (e: React.FormEvent) => {
    e.preventDefault();
    if (!backendUrl.trim().startsWith("https://")) {
      onNotify("Backend URL must start with https://", "error");
      return;
    }
    setSaving(true);
    window.setTimeout(() => {
      setSaving(false);
      onNotify(`Updated ${secretName} (${backend}) — clears BackendAuthExpired on next reconcile`);
    }, 250);
  };

  return (
    <section aria-label="Namespace and Account Settings" className="flex flex-1 flex-col gap-6 bg-card p-4 lg:p-6">
      <div className="border-b border-border pb-4">
        <h1 className="text-xl font-semibold tracking-tight text-foreground">
          Settings &amp; Namespace
        </h1>
        <p className="mt-1 text-xs text-muted-foreground">
          Okta identity, namespace quota accounting, per-user <code>UserCredentials</code> backend configuration, and theme preference.
        </p>
      </div>

      <div className="grid max-w-3xl gap-6">
        {/* Namespace & Quota */}
        <div className="grid gap-3 rounded-lg border border-border p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-[15px] font-semibold text-foreground">
              Identity &amp; Namespace
            </h2>
            <button
              type="button"
              onClick={onOpenOnboarding}
              className="h-7 cursor-pointer rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted"
            >
              Inspect Onboarding Status
            </button>
          </div>
          <dl className="grid gap-3 text-xs sm:grid-cols-2">
            <div>
              <dt className="text-muted-foreground">Okta Subject &amp; Email</dt>
              <dd className="mt-0.5 font-mono text-[13px] text-foreground">
                okta|alex · alex@company.com
              </dd>
            </div>
            <div>
              <dt className="text-muted-foreground">Team</dt>
              <dd className="mt-0.5 font-mono text-[13px] text-foreground">eng</dd>
            </div>
            <div className="sm:col-span-2">
              <dt className="text-muted-foreground">User Namespace (u-&lt;32-hex&gt;)</dt>
              <dd className="mt-1 flex flex-wrap items-center gap-2">
                <code className="break-all font-mono text-[13px] text-foreground">
                  {FULL_USER_NAMESPACE}
                </code>
                <button
                  type="button"
                  onClick={() => void copyNamespace()}
                  className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-input bg-card px-2 text-xs font-medium hover:bg-muted"
                >
                  <Copy className="h-3 w-3" aria-hidden="true" />
                  <span>Copy</span>
                </button>
              </dd>
            </div>
            <div className="sm:col-span-2">
              <dt className="text-muted-foreground">
                Namespace ResourceQuota (<code>count/kennels.control-plane.agentfarm.dev</code>)
              </dt>
              <dd className="mt-0.5 font-mono text-[13px] tabular-nums text-foreground">
                {quotaUsed} / {quotaLimit} used ({quotaUsed - terminatingCount} active + {terminatingCount} terminating)
              </dd>
            </div>
          </dl>
        </div>

        {/* UserCredentials Backend Configuration */}
        <form
          onSubmit={handleSaveCredentials}
          className="grid gap-3 rounded-lg border border-border p-4"
        >
          <div className="flex items-center gap-2">
            <KeyRound className="h-4 w-4 text-muted-foreground" aria-hidden="true" />
            <h2 className="text-[15px] font-semibold text-foreground">
              UserCredentials Secret Store (<code>user-credentials</code>)
            </h2>
          </div>
          <p className="text-xs leading-relaxed text-muted-foreground">
            Configures the per-user Kubernetes Secret read by your namespace&apos;s <code>SecretStore</code>. Re-authenticate here if a sandbox reports <code>BackendAuthExpired</code>.
          </p>

          <div
            role="note"
            className="flex items-start gap-2 rounded-md border border-status-provisioning-border bg-status-provisioning-bg px-3 py-2 text-xs text-status-provisioning"
          >
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
            <span>
              <strong>Trust notice:</strong> Backend URLs are not allowlisted or validated by the operator. Only enter approved corporate Secret Manager / OpenBao / Vault endpoints.
            </span>
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <div className="grid gap-1">
              <label htmlFor="cred-backend" className="text-xs font-medium">
                Secret Backend
              </label>
              <select
                id="cred-backend"
                value={backend}
                onChange={(e) => setBackend(e.target.value as "secret-manager" | "openbao" | "vault")}
                className="h-8 rounded-md border border-input bg-card px-2 font-mono text-xs"
              >
                <option value="secret-manager">secret-manager (v1alpha1 active)</option>
                <option value="openbao" disabled>openbao (v1alpha1 gated)</option>
                <option value="vault" disabled>vault (v1alpha1 gated)</option>
              </select>
            </div>
            <div className="grid gap-1">
              <label htmlFor="cred-secret-name" className="text-xs font-medium">
                Secret Name (<code>secretRef</code>)
              </label>
              <input
                id="cred-secret-name"
                type="text"
                value={secretName}
                onChange={(e) => setSecretName(e.target.value)}
                className="h-8 rounded-md border border-input bg-card px-2.5 font-mono text-[13px]"
              />
            </div>
            <div className="grid gap-1 sm:col-span-2">
              <label htmlFor="cred-backend-url" className="text-xs font-medium">
                Backend Endpoint URL
              </label>
              <input
                id="cred-backend-url"
                type="url"
                value={backendUrl}
                onChange={(e) => setBackendUrl(e.target.value)}
                className="h-8 rounded-md border border-input bg-card px-2.5 font-mono text-[13px]"
              />
            </div>
          </div>

          <div className="flex justify-end">
            <button
              type="submit"
              disabled={saving}
              className="h-8 cursor-pointer rounded-md bg-primary px-3 text-[13px] font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-60"
            >
              {saving ? "Saving…" : "Save & Re-authenticate Backend"}
            </button>
          </div>
        </form>

        {/* Appearance / Theme Preference */}
        <div className="grid gap-3 rounded-lg border border-border p-4">
          <h2 className="text-[15px] font-semibold text-foreground">Appearance</h2>
          <p className="text-xs text-muted-foreground">
            First-class WCAG 2.1 AA Light and Dark themes. Defaults to your operating system preference with zero white flash.
          </p>
          <div className="flex flex-wrap gap-2" role="group" aria-label="Color theme preference">
            {(
              [
                { id: "system", label: "System", Icon: Monitor },
                { id: "light", label: "Light", Icon: Sun },
                { id: "dark", label: "Dark", Icon: Moon },
              ] as const
            ).map(({ id, label, Icon }) => (
              <button
                key={id}
                type="button"
                aria-pressed={themePref === id}
                onClick={() => onThemeChange(id)}
                className={`inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-md border px-3 text-xs font-medium ${
                  themePref === id
                    ? "border-primary bg-primary text-primary-foreground"
                    : "border-input bg-card text-foreground hover:bg-muted"
                }`}
              >
                <Icon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>{label}</span>
              </button>
            ))}
          </div>
        </div>
      </div>
    </section>
  );
}
