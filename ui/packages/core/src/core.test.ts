import assert from "node:assert/strict";
import test from "node:test";
import {
  buildBrowserBootstrapUrl,
  createSandboxSchema,
  normalizeKennelPhase,
  tokenStore,
} from "./index.ts";

test("normalizeKennelPhase maps all 6 v1alpha1 phases + deletionTimestamp", () => {
  assert.equal(normalizeKennelPhase("Pending"), "provisioning");
  assert.equal(normalizeKennelPhase("Provisioning"), "provisioning");
  assert.equal(normalizeKennelPhase("Ready"), "ready");
  assert.equal(normalizeKennelPhase("Suspended"), "suspended");
  assert.equal(normalizeKennelPhase("Failed"), "failed");
  assert.equal(normalizeKennelPhase("Deleting"), "terminating");
  assert.equal(
    normalizeKennelPhase("Ready", "2026-12-30T15:00:00Z"),
    "terminating"
  );
});

test("createSandboxSchema accepts valid user-chosen DNS-1123 sandbox ID", () => {
  const res = createSandboxSchema.safeParse({
    name: "test-project",
    profile: "terminal",
    repoURL: "https://github.com/org/repo.git",
    gitRef: "main",
    overrides: {
      cpu: 4,
      memoryGi: 8,
      ports: [8080],
      env: { IS_SANDBOX: "1" },
    },
  });
  assert.equal(res.success, true);
});

test("createSandboxSchema enforces v1alpha1 CEL & webhook restrictions", () => {
  // Forbidden AGENTFARM_ env prefix
  const envRes = createSandboxSchema.safeParse({
    name: "test-project",
    profile: "terminal",
    overrides: { env: { AGENTFARM_SECRET: "1" } },
  });
  assert.equal(envRes.success, false);

  // gitRef requires repoURL
  const gitRes = createSandboxSchema.safeParse({
    name: "test-project",
    profile: "terminal",
    gitRef: "main",
  });
  assert.equal(gitRes.success, false);

  // Memory > 8Gi rejected
  const memRes = createSandboxSchema.safeParse({
    name: "test-project",
    profile: "terminal",
    overrides: { memoryGi: 16 },
  });
  assert.equal(memRes.success, false);

  // Past shutdownTime rejected on create
  const ttlRes = createSandboxSchema.safeParse({
    name: "test-project",
    profile: "terminal",
    shutdownTime: "2020-01-01T00:00:00Z",
  });
  assert.equal(ttlRes.success, false);
});

test("InMemoryTokenStore expires stale tokens and formats browser bootstrap URL", () => {
  tokenStore.clearAll();
  const future = Math.floor(Date.now() / 1000) + 600;
  const entry = {
    token: "v2.k1.payload.sig",
    namespace: "u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d",
    sandboxId: "test-project",
    launchPort: 7681,
    expiresAtUnix: future,
    scope: "browser-session" as const,
  };
  tokenStore.set(entry);
  assert.equal(tokenStore.get(entry.namespace, entry.sandboxId)?.token, entry.token);
  assert.equal(
    buildBrowserBootstrapUrl("https://router.example.com/", entry),
    "https://router.example.com/sandbox/u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d/test-project/7681/?token=v2.k1.payload.sig"
  );

  tokenStore.set({ ...entry, expiresAtUnix: Math.floor(Date.now() / 1000) - 10 });
  assert.equal(tokenStore.get(entry.namespace, entry.sandboxId), undefined);
});
