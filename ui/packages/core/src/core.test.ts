import assert from "node:assert/strict";
import test from "node:test";
import {
  buildBrowserBootstrapUrl,
  ControlPlaneApiError,
  ControlPlaneClient,
  createSandboxSchema,
  CSRF_COOKIE_NAME,
  CSRF_HEADER_NAME,
  isOfflineFallbackError,
  NonJsonResponseError,
  normalizeKennelPhase,
  SessionExpiredError,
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
    browserURL: "https://router.prod.example.com/sandbox/u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d/test-project/",
  };
  tokenStore.set(entry);
  const cached = tokenStore.get(entry.namespace, entry.sandboxId);
  assert.equal(cached?.token, entry.token);
  assert.equal(cached?.browserURL, entry.browserURL);
  assert.equal(
    buildBrowserBootstrapUrl("https://router.example.com/", entry),
    "https://router.example.com/sandbox/u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d/test-project/7681/?token=v2.k1.payload.sig"
  );

  tokenStore.set({ ...entry, expiresAtUnix: Math.floor(Date.now() / 1000) - 10 });
  assert.equal(tokenStore.get(entry.namespace, entry.sandboxId), undefined);
});

async function withMockEnv<T>(
  fn: (calls: Array<{ url: string; init?: RequestInit }>) => Promise<T>,
  handler: (url: string, init?: RequestInit) => Response | Promise<Response>,
  cookie = ""
): Promise<T> {
  const origFetch = globalThis.fetch;
  const origDocumentDescriptor = Object.getOwnPropertyDescriptor(globalThis, "document");
  const calls: Array<{ url: string; init?: RequestInit }> = [];

  globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    calls.push({ url, init });
    return handler(url, init);
  }) as typeof fetch;

  Object.defineProperty(globalThis, "document", {
    configurable: true,
    value: { cookie },
  });

  try {
    return await fn(calls);
  } finally {
    globalThis.fetch = origFetch;
    if (origDocumentDescriptor) {
      Object.defineProperty(globalThis, "document", origDocumentDescriptor);
    } else {
      delete (globalThis as { document?: unknown }).document;
    }
  }
}

test("ControlPlaneClient attaches X-AgentFarm-CSRF only on mutating methods", async () => {
  const client = new ControlPlaneClient();
  await withMockEnv(
    async (calls) => {
      await client.listApiKeys();
      await client.createApiKey("Laptop");
      await client.deleteApiKey("key-123");

      const getHeaders = calls[0].init?.headers as Record<string, string>;
      const postHeaders = calls[1].init?.headers as Record<string, string>;
      const deleteHeaders = calls[2].init?.headers as Record<string, string>;

      assert.equal(getHeaders[CSRF_HEADER_NAME], undefined);
      assert.equal(postHeaders[CSRF_HEADER_NAME], "csrf-token-abc");
      assert.equal(deleteHeaders[CSRF_HEADER_NAME], "csrf-token-abc");
      assert.equal(calls[2].url, "/v1/keys/key-123");
      assert.equal(calls[2].init?.method, "DELETE");
    },
    (url, init) => {
      if (url === "/v1/keys" && init?.method === "GET") {
        return new Response(JSON.stringify({ keys: [] }), {
          status: 200,
          headers: { "content-type": "application/json" },
        });
      }
      if (url === "/v1/keys" && init?.method === "POST") {
        return new Response(
          JSON.stringify({
            key: { id: "key-123", name: "Laptop", prefix: "af_k_123456", createdAt: "2026-12-30T00:00:00Z" },
            secret: "af_k_secret",
          }),
          { status: 200, headers: { "content-type": "application/json" } }
        );
      }
      return new Response(JSON.stringify({ status: "deleted" }), {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    },
    `other=1; ${CSRF_COOKIE_NAME}=csrf-token-abc`
  );
});

test("ControlPlaneClient throws SessionExpiredError on 401 and never marks it offline", async () => {
  const client = new ControlPlaneClient();
  await withMockEnv(
    async () => {
      await assert.rejects(
        () => client.listSandboxes(),
        (err: unknown) => {
          assert.ok(err instanceof SessionExpiredError);
          assert.equal(err.status, 401);
          assert.equal(isOfflineFallbackError(err), false);
          return true;
        }
      );
    },
    () =>
      new Response(JSON.stringify({ error: "unauthorized" }), {
        status: 401,
        headers: { "content-type": "application/json" },
      })
  );

  assert.equal(isOfflineFallbackError(new NonJsonResponseError(404, "not json")), true);
  assert.equal(isOfflineFallbackError(new TypeError("Failed to fetch")), true);
});

test("ControlPlaneClient createSandbox sends additive fields and omits unknown fields", async () => {
  const client = new ControlPlaneClient();
  await withMockEnv(
    async (calls) => {
      const resp = await client.createSandbox({
        name: "payments-api",
        profile: "terminal",
        displayName: "Payments API",
        failedPodPolicy: "Retain",
        deletionPolicy: "Retain",
        operatingMode: "Running",
        overrides: {
          cpu: 2,
          memoryGi: 4,
          ports: [8080],
          env: { IS_SANDBOX: "1" },
          image: "ghcr.io/org/img@sha256:" + "a".repeat(64),
        },
      });
      assert.equal(resp.kennelName, "payments-api");
      assert.equal(resp.phase, "Pending");
      assert.equal(resp.browserURL, "https://router.local/sandbox/u-1/payments-api/");

      const body = JSON.parse(String(calls[0].init?.body)) as Record<string, unknown>;
      assert.equal(body.displayName, "Payments API");
      assert.equal(body.failedPodPolicy, "Retain");
      assert.equal(body.deletionPolicy, "Retain");
      assert.equal("operatingMode" in body, false);
      assert.deepEqual(body.overrides, {
        cpu: 2,
        memoryGi: 4,
        ports: [8080],
        env: { IS_SANDBOX: "1" },
      });
    },
    () =>
      new Response(
        JSON.stringify({
          namespace: "u-1",
          kennelName: "payments-api",
          token: "v2.tok",
          expiresAtUnix: 1900000000,
          phase: "Pending",
          apiURL: "https://api.local",
          browserURL: "https://router.local/sandbox/u-1/payments-api/",
        }),
        { status: 200, headers: { "content-type": "application/json" } }
      )
  );
});

test("ControlPlaneClient deleteSandbox passes dryRun=true query param", async () => {
  const client = new ControlPlaneClient();
  await withMockEnv(
    async (calls) => {
      const res = await client.deleteSandbox("u-abc", "payments-api", { dryRun: true });
      assert.equal(res.status, "dry-run");
      assert.deepEqual(res.impactedResources, ["Kennel u-abc/payments-api", "Sandbox u-abc/payments-api"]);
      assert.equal(calls[0].url, "/v1/sandboxes/payments-api?namespace=u-abc&dryRun=true");
      assert.equal(calls[0].init?.method, "DELETE");
    },
    () =>
      new Response(
        JSON.stringify({
          status: "dry-run",
          impactedResources: ["Kennel u-abc/payments-api", "Sandbox u-abc/payments-api"],
        }),
        { status: 200, headers: { "content-type": "application/json" } }
      )
  );
});

test("ControlPlaneClient streamChat parses incremental SSE chunks, handles errors, 401, and abort", async () => {
  const client = new ControlPlaneClient();
  const enc = new TextEncoder();

  // Happy path with split chunk boundaries
  await withMockEnv(
    async (calls) => {
      const chunks: string[] = [];
      await client.streamChat("payments-api", "hello", {
        namespace: "u-1",
        onChunk: (t) => chunks.push(t),
      });
      assert.deepEqual(chunks, ["Hello, ", "world!"]);
      const headers = calls[0].init?.headers as Record<string, string>;
      assert.equal(headers.Accept, "text/event-stream");
      assert.equal(headers[CSRF_HEADER_NAME], "csrf-sse");
    },
    () => {
      const stream = new ReadableStream({
        start(controller) {
          controller.enqueue(enc.encode('event: chunk\ndata: {"text":"Hello, '));
          controller.enqueue(enc.encode('"}\n\nevent: chunk\ndata: {"text":"world!"}\n\n'));
          controller.enqueue(enc.encode('event: done\ndata: {"done":true}\n\n'));
          controller.close();
        },
      });
      return new Response(stream, {
        status: 200,
        headers: { "content-type": "text/event-stream" },
      });
    },
    `${CSRF_COOKIE_NAME}=csrf-sse`
  );

  // Error frame cancels the underlying stream reader before releasing lock
  let cancelledOnError = false;
  await withMockEnv(
    async () => {
      await assert.rejects(
        () => client.streamChat("payments-api", "fail", { onChunk: () => {} }),
        /boom/
      );
      assert.equal(cancelledOnError, true);
    },
    () => {
      const stream = new ReadableStream({
        start(controller) {
          controller.enqueue(enc.encode('event: error\ndata: {"error":"boom"}\n\n'));
        },
        cancel() {
          cancelledOnError = true;
        },
      });
      return new Response(stream, {
        status: 200,
        headers: { "content-type": "text/event-stream" },
      });
    }
  );

  // 401 SessionExpiredError
  await withMockEnv(
    async () => {
      await assert.rejects(
        () => client.streamChat("payments-api", "hi", { onChunk: () => {} }),
        SessionExpiredError
      );
    },
    () =>
      new Response(JSON.stringify({ error: "session expired" }), {
        status: 401,
        headers: { "content-type": "application/json" },
      })
  );

  // AbortSignal cancellation
  await withMockEnv(
    async () => {
      const ac = new AbortController();
      const chunks: string[] = [];
      const promise = client.streamChat("payments-api", "long", {
        signal: ac.signal,
        onChunk: (t) => {
          chunks.push(t);
          ac.abort();
        },
      });
      await assert.rejects(promise, (err: unknown) => (err as Error).name === "AbortError");
      assert.deepEqual(chunks, ["part-1"]);
    },
    (_url, init) => {
      const signal = init?.signal;
      const stream = new ReadableStream({
        start(controller) {
          controller.enqueue(enc.encode('event: chunk\ndata: {"text":"part-1"}\n\n'));
          if (signal) {
            signal.addEventListener("abort", () => {
              controller.error(Object.assign(new Error("Aborted"), { name: "AbortError" }));
            });
          }
        },
      });
      return new Response(stream, {
        status: 200,
        headers: { "content-type": "text/event-stream" },
      });
    }
  );
});

test("ControlPlaneClient listSandboxes maps backend SandboxSummary JSON", async () => {
  const client = new ControlPlaneClient();
  await withMockEnv(
    async () => {
      const res = await client.listSandboxes();
      assert.equal(res.sandboxes.length, 1);
      assert.equal(res.sandboxes[0].id, "payments-api");
      assert.equal(res.sandboxes[0].ownerHandle, "alex");
      assert.equal(res.sandboxes[0].rawPhase, "Ready");
      assert.equal(res.sandboxes[0].repoDisplay, "org/payments@main");
      assert.equal(res.sandboxes[0].observedGeneration, 2);
      assert.equal(res.sandboxes[0].conditions[0].label, "Sandbox is ready");
    },
    () =>
      new Response(
        JSON.stringify({
          sandboxes: [
            {
              name: "payments-api",
              namespace: "u-abc",
              profile: "terminal",
              owner: "alex@company.com",
              repoURL: "https://github.com/org/payments.git",
              gitRef: "main",
              operatingMode: "Running",
              phase: "Ready",
              gatewayKeyRef: "payments-api-gateway-key",
              generation: 2,
              conditions: [
                {
                  type: "Ready",
                  status: "True",
                  reason: "SandboxReady",
                  message: "Sandbox is ready",
                  lastTransitionTime: "2026-12-30T10:00:00Z",
                  observedGeneration: 2,
                },
              ],
            },
          ],
        }),
        { status: 200, headers: { "content-type": "application/json" } }
      )
  );
});

test("ControlPlaneClient v1.5 Presets, Health, and Admin methods propagate CSRF and paths", async () => {
  const client = new ControlPlaneClient();
  const csrf = "csrf-v15-token";

  await withMockEnv(
    async (calls) => {
      await client.getCurrentUser();
      await client.getAuthMe();
      await client.listPresets({ kind: "skill", scope: "team" });
      await client.getPreset("00000000-0000-4000-8000-000000000001");
      await client.createPreset({
        kind: "skill",
        name: "Race Checks",
        scope: "personal",
        content: "Run go test -race",
      });
      await client.updatePreset("preset-1", {
        kind: "skill",
        name: "Race Checks v2",
        scope: "personal",
        content: "Run go test -race -count=1",
      });
      await client.deletePreset("preset-1");
      await client.getActivitySummary();
      await client.lookupRequestID("req_abc:1");
      await client.listAdminTeams();
      await client.updateAdminTeam("platform", {
        members: ["alex@company.com"],
        leadGroups: ["team-leads:platform"],
        budgetNotes: "5/user",
      });
      await client.listAdminUsers();
      await client.deleteAdminUser("u-abc", { dryRun: true });
      await client.forceDeleteAdminUser("u-abc", true);

      assert.equal(calls[0].url, "/v1/users/me");
      assert.equal(calls[1].url, "/auth/me");
      assert.equal(calls[2].url, "/v1/presets?kind=skill&scope=team");
      assert.equal(calls[3].url, "/v1/presets/00000000-0000-4000-8000-000000000001");
      assert.equal(calls[4].url, "/v1/presets");
      assert.equal((calls[4].init?.headers as Record<string, string>)[CSRF_HEADER_NAME], csrf);
      assert.equal(calls[5].url, "/v1/presets/preset-1");
      assert.equal(calls[5].init?.method, "PUT");
      assert.equal((calls[5].init?.headers as Record<string, string>)[CSRF_HEADER_NAME], csrf);
      assert.equal(calls[6].url, "/v1/presets/preset-1");
      assert.equal(calls[6].init?.method, "DELETE");
      assert.equal(calls[7].url, "/v1/health/activity");
      assert.equal(calls[8].url, "/v1/health/requests/req_abc%3A1");
      assert.equal(calls[9].url, "/v1/admin/teams");
      assert.equal(calls[10].url, "/v1/admin/teams/platform");
      assert.equal(calls[10].init?.method, "PUT");
      assert.equal(calls[11].url, "/v1/admin/users");
      assert.equal(calls[12].url, "/v1/admin/users/u-abc?dryRun=true");
      assert.equal(calls[13].url, "/v1/admin/users/u-abc/force-delete");
      assert.equal((calls[13].init?.headers as Record<string, string>)[CSRF_HEADER_NAME], csrf);
    },
    () =>
      new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { "content-type": "application/json" },
      }),
    `${CSRF_COOKIE_NAME}=${csrf}`
  );
});

test("createSandboxSchema validates optional preset UUIDs", () => {
  const valid = createSandboxSchema.safeParse({
    name: "test-project",
    profile: "terminal",
    presets: ["00000000-0000-4000-8000-000000000001"],
  });
  assert.equal(valid.success, true);

  const invalid = createSandboxSchema.safeParse({
    name: "test-project",
    profile: "terminal",
    presets: ["not-a-uuid"],
  });
  assert.equal(invalid.success, false);
});

test("ControlPlaneClient user & credentials methods send expected paths, payloads, and CSRF headers", async () => {
  const client = new ControlPlaneClient();
  await withMockEnv(
    async (calls) => {
      const me = await client.getMe();
      assert.equal(me.namespace, "u-abc");
      assert.equal(me.email, "alex@company.com");
      assert.equal(me.conditions?.[0].type, "Ready");

      const onboarded = await client.onboardUser();
      assert.equal(onboarded.name, "u-abc");
      assert.equal(onboarded.team, "eng");

      const creds = await client.setUserCredentials("my-gcp-project", '{"type":"service_account"}');
      assert.equal(creds.status, "saved");

      const mcp = await client.writeMCPCredentials({ GITHUB_TOKEN: "ghp_test", SLACK_KEY: "xoxb_test" });
      assert.equal(mcp.status, "saved");
      assert.equal(mcp.backendPath, "teams/eng/users/abc/mcp");

      assert.equal(calls.length, 4);

      // GET /v1/users/me must NOT attach CSRF header
      assert.equal(calls[0].url, "/v1/users/me");
      assert.equal(calls[0].init?.method, "GET");
      assert.equal((calls[0].init?.headers as Record<string, string>)[CSRF_HEADER_NAME], undefined);

      // POST /v1/users/onboard attaches CSRF and sends {}
      assert.equal(calls[1].url, "/v1/users/onboard");
      assert.equal(calls[1].init?.method, "POST");
      assert.equal((calls[1].init?.headers as Record<string, string>)[CSRF_HEADER_NAME], "csrf-user-1");
      assert.deepEqual(JSON.parse(String(calls[1].init?.body)), {});

      // POST /v1/users/credentials attaches CSRF and sends { projectID, credentialsJSON }
      assert.equal(calls[2].url, "/v1/users/credentials");
      assert.equal(calls[2].init?.method, "POST");
      assert.equal((calls[2].init?.headers as Record<string, string>)[CSRF_HEADER_NAME], "csrf-user-1");
      assert.deepEqual(JSON.parse(String(calls[2].init?.body)), {
        projectID: "my-gcp-project",
        credentialsJSON: '{"type":"service_account"}',
      });

      // POST /v1/users/credentials/mcp attaches CSRF and sends { credentials }
      assert.equal(calls[3].url, "/v1/users/credentials/mcp");
      assert.equal(calls[3].init?.method, "POST");
      assert.equal((calls[3].init?.headers as Record<string, string>)[CSRF_HEADER_NAME], "csrf-user-1");
      assert.deepEqual(JSON.parse(String(calls[3].init?.body)), {
        credentials: { GITHUB_TOKEN: "ghp_test", SLACK_KEY: "xoxb_test" },
      });
    },
    (url, init) => {
      if (url === "/v1/users/me" && init?.method === "GET") {
        return new Response(
          JSON.stringify({
            name: "u-abc",
            namespace: "u-abc",
            subject: "okta|alex",
            email: "alex@company.com",
            team: "eng",
            displayName: "Alex",
            conditions: [{ type: "Ready", status: "True", reason: "Reconciled" }],
          }),
          { status: 200, headers: { "content-type": "application/json" } }
        );
      }
      if (url === "/v1/users/onboard" && init?.method === "POST") {
        return new Response(
          JSON.stringify({
            name: "u-abc",
            namespace: "u-abc",
            subject: "okta|alex",
            email: "alex@company.com",
            team: "eng",
          }),
          { status: 200, headers: { "content-type": "application/json" } }
        );
      }
      if (url === "/v1/users/credentials" && init?.method === "POST") {
        return new Response(JSON.stringify({ status: "saved" }), {
          status: 200,
          headers: { "content-type": "application/json" },
        });
      }
      if (url === "/v1/users/credentials/mcp" && init?.method === "POST") {
        return new Response(
          JSON.stringify({ status: "saved", backendPath: "teams/eng/users/abc/mcp" }),
          { status: 200, headers: { "content-type": "application/json" } }
        );
      }
      return new Response(JSON.stringify({ error: "unexpected route" }), {
        status: 500,
        headers: { "content-type": "application/json" },
      });
    },
    `${CSRF_COOKIE_NAME}=csrf-user-1`
  );
});

test("ControlPlaneClient getMe surfaces 404 ControlPlaneApiError and 401 SessionExpiredError", async () => {
  const client = new ControlPlaneClient();

  await withMockEnv(
    async () => {
      await assert.rejects(
        () => client.getMe(),
        (err: unknown) => {
          assert.ok(err instanceof ControlPlaneApiError);
          assert.equal(err.status, 404);
          assert.equal(isOfflineFallbackError(err), false);
          return true;
        }
      );
    },
    () =>
      new Response(JSON.stringify({ error: "user not found" }), {
        status: 404,
        headers: { "content-type": "application/json" },
      })
  );

  await withMockEnv(
    async () => {
      await assert.rejects(
        () => client.getMe(),
        (err: unknown) => {
          assert.ok(err instanceof SessionExpiredError);
          assert.equal(err.status, 401);
          assert.equal(isOfflineFallbackError(err), false);
          return true;
        }
      );
    },
    () =>
      new Response(JSON.stringify({ error: "unauthorized" }), {
        status: 401,
        headers: { "content-type": "application/json" },
      })
  );
});
