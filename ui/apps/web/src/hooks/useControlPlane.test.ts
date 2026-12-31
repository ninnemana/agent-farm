import assert from "node:assert/strict";
import test from "node:test";
import {
  ControlPlaneApiError,
  DEFAULT_PROFILES,
  INITIAL_SANDBOXES,
  NonJsonResponseError,
  SessionExpiredError,
  type ApiKeySummary,
  type Sandbox,
  type UserMeResponse,
} from "@agent-farm/core";
import {
  fetchActivitySummaryForQuery,
  fetchAdminTeamsForQuery,
  fetchAdminUsersForQuery,
  fetchApiKeysForQuery,
  fetchCurrentUserForQuery,
  fetchPresetsForQuery,
  fetchProfilesForQuery,
  fetchSandboxesForQuery,
  fetchUserMeForQuery,
  MAX_QUERY_RETRIES,
  resolveSandboxesMode,
  retryAuthQueries,
  selectVisibleSandboxes,
  shouldPollUserMe,
  shouldRetryQuery,
} from "./useControlPlane.ts";

test("shouldRetryQuery stops immediately on 401, offline fallback, and 4xx API errors", () => {
  assert.equal(shouldRetryQuery(0, new SessionExpiredError()), false);
  assert.equal(shouldRetryQuery(0, new TypeError("Failed to fetch")), false);
  assert.equal(shouldRetryQuery(0, new NonJsonResponseError(200, "HTML fallback")), false);
  assert.equal(shouldRetryQuery(0, new ControlPlaneApiError(502, "Bad Gateway")), false);
  assert.equal(shouldRetryQuery(0, new ControlPlaneApiError(503, "Service Unavailable")), false);
  assert.equal(shouldRetryQuery(0, new ControlPlaneApiError(504, "Gateway Timeout")), false);

  for (const status of [400, 403, 404, 409, 422, 429]) {
    assert.equal(
      shouldRetryQuery(0, new ControlPlaneApiError(status, `HTTP ${status}`)),
      false,
      `expected 4xx status ${status} not to retry`
    );
  }
});

test("shouldRetryQuery bounds retries on 5xx and unexpected errors", () => {
  const err500 = new ControlPlaneApiError(500, "Internal Server Error");
  assert.equal(shouldRetryQuery(0, err500), true);
  assert.equal(shouldRetryQuery(1, err500), true);
  assert.equal(shouldRetryQuery(MAX_QUERY_RETRIES, err500), false);
  assert.equal(shouldRetryQuery(MAX_QUERY_RETRIES + 5, err500), false);

  const unexpected = new Error("Unexpected failure");
  assert.equal(shouldRetryQuery(0, unexpected), true);
  assert.equal(shouldRetryQuery(1, unexpected), true);
  assert.equal(shouldRetryQuery(2, unexpected), false);
});

test("resolveSandboxesMode keeps live mode on live 403/500 errors and retries", () => {
  assert.equal(
    resolveSandboxesMode({
      sessionExpired: false,
      dataMode: undefined,
      isError: true,
      error: new ControlPlaneApiError(403, "Forbidden"),
      failureReason: new ControlPlaneApiError(403, "Forbidden"),
    }),
    "live"
  );

  // Even while retrying a 500 before isError settles, stay in live mode.
  assert.equal(
    resolveSandboxesMode({
      sessionExpired: false,
      dataMode: undefined,
      isError: false,
      error: null,
      failureReason: new ControlPlaneApiError(500, "Internal Server Error"),
    }),
    "live"
  );

  assert.equal(
    resolveSandboxesMode({
      sessionExpired: true,
      dataMode: "demo",
      isError: false,
      error: null,
      failureReason: null,
    }),
    "live"
  );

  assert.equal(
    resolveSandboxesMode({
      sessionExpired: false,
      dataMode: "demo",
      isError: false,
      error: null,
      failureReason: null,
    }),
    "demo"
  );
});

test("selectVisibleSandboxes never renders demo fixtures when mode is live", () => {
  const liveSandbox: Sandbox = { ...INITIAL_SANDBOXES[0], id: "live-sb" };

  assert.deepEqual(
    selectVisibleSandboxes({
      mode: "live",
      data: undefined,
      localOverrides: INITIAL_SANDBOXES,
    }),
    []
  );

  // Even if stale cached data was demo, live mode must not leak demo items.
  assert.deepEqual(
    selectVisibleSandboxes({
      mode: "live",
      data: { mode: "demo", items: INITIAL_SANDBOXES },
      localOverrides: INITIAL_SANDBOXES,
    }),
    []
  );

  assert.deepEqual(
    selectVisibleSandboxes({
      mode: "live",
      data: { mode: "live", items: [liveSandbox] },
      localOverrides: INITIAL_SANDBOXES,
    }),
    [liveSandbox]
  );

  assert.deepEqual(
    selectVisibleSandboxes({
      mode: "demo",
      data: { mode: "demo", items: INITIAL_SANDBOXES },
      localOverrides: [liveSandbox],
    }),
    [liveSandbox]
  );
});

test("fetchSandboxesForQuery falls back to demo only on offline errors, rethrowing 401/403/500", async () => {
  const offlineRes = await fetchSandboxesForQuery({
    listSandboxes: async () => {
      throw new TypeError("Failed to fetch");
    },
  });
  assert.equal(offlineRes.mode, "demo");
  assert.deepEqual(offlineRes.items, INITIAL_SANDBOXES);

  await assert.rejects(
    () =>
      fetchSandboxesForQuery({
        listSandboxes: async () => {
          throw new SessionExpiredError();
        },
      }),
    SessionExpiredError
  );

  await assert.rejects(
    () =>
      fetchSandboxesForQuery({
        listSandboxes: async () => {
          throw new ControlPlaneApiError(403, "Forbidden");
        },
      }),
    (err: unknown) => err instanceof ControlPlaneApiError && err.status === 403
  );

  await assert.rejects(
    () =>
      fetchSandboxesForQuery({
        listSandboxes: async () => {
          throw new ControlPlaneApiError(500, "Internal Server Error");
        },
      }),
    (err: unknown) => err instanceof ControlPlaneApiError && err.status === 500
  );
});

test("fetchApiKeysForQuery never injects demo fixtures on transient or API errors", async () => {
  const liveKey: ApiKeySummary = {
    id: "live-k-1",
    name: "CI Key",
    prefix: "af_k_live…",
    createdAt: "2026-12-30",
  };
  const ok = await fetchApiKeysForQuery({
    listApiKeys: async () => ({ keys: [liveKey] }),
  });
  assert.deepEqual(ok, [liveKey]);

  await assert.rejects(
    () =>
      fetchApiKeysForQuery({
        listApiKeys: async () => {
          throw new TypeError("Failed to fetch");
        },
      }),
    TypeError
  );

  await assert.rejects(
    () =>
      fetchApiKeysForQuery({
        listApiKeys: async () => {
          throw new ControlPlaneApiError(503, "Service Unavailable");
        },
      }),
    (err: unknown) => err instanceof ControlPlaneApiError && err.status === 503
  );

  await assert.rejects(
    () =>
      fetchApiKeysForQuery({
        listApiKeys: async () => {
          throw new SessionExpiredError();
        },
      }),
    SessionExpiredError
  );
});

test("fetchProfilesForQuery falls back to DEFAULT_PROFILES on offline errors and rethrows live errors", async () => {
  const offlineProfiles = await fetchProfilesForQuery({
    listProfiles: async () => {
      throw new NonJsonResponseError(404, "Not JSON");
    },
  });
  assert.deepEqual(offlineProfiles, DEFAULT_PROFILES);

  await assert.rejects(
    () =>
      fetchProfilesForQuery({
        listProfiles: async () => {
          throw new ControlPlaneApiError(500, "Internal Server Error");
        },
      }),
    (err: unknown) => err instanceof ControlPlaneApiError && err.status === 500
  );
});

test("fetchUserMeForQuery handles 200 onboarded, 404 not onboarded, 401 and 500 rethrows", async () => {
  const sampleUser: UserMeResponse = {
    name: "u-abc",
    namespace: "u-abc",
    subject: "okta|alex",
    email: "alex@company.com",
    team: "eng",
    conditions: [{ type: "Ready", status: "True", reason: "Reconciled" }],
  };

  const onboarded = await fetchUserMeForQuery({
    getMe: async () => sampleUser,
  });
  assert.deepEqual(onboarded, { onboarded: true, user: sampleUser });

  const notOnboarded = await fetchUserMeForQuery({
    getMe: async () => {
      throw new ControlPlaneApiError(404, "user not found");
    },
  });
  assert.deepEqual(notOnboarded, { onboarded: false, user: null });

  await assert.rejects(
    () =>
      fetchUserMeForQuery({
        getMe: async () => {
          throw new SessionExpiredError();
        },
      }),
    SessionExpiredError
  );

  await assert.rejects(
    () =>
      fetchUserMeForQuery({
        getMe: async () => {
          throw new ControlPlaneApiError(500, "Internal Server Error");
        },
      }),
    (err: unknown) => err instanceof ControlPlaneApiError && err.status === 500
  );
});

test("shouldPollUserMe polls only while onboarded, not Ready, and not terminating", () => {
  const baseUser: UserMeResponse = {
    name: "u-abc",
    namespace: "u-abc",
    subject: "okta|alex",
    email: "alex@company.com",
  };

  assert.equal(shouldPollUserMe(undefined), false);
  assert.equal(shouldPollUserMe({ onboarded: false, user: null }), false);
  assert.equal(shouldPollUserMe({ onboarded: true, user: { ...baseUser, conditions: [] } }), true);
  assert.equal(
    shouldPollUserMe({
      onboarded: true,
      user: { ...baseUser, conditions: [{ type: "Ready", status: "False", reason: "Pending" }] },
    }),
    true
  );
  assert.equal(
    shouldPollUserMe({
      onboarded: true,
      user: { ...baseUser, conditions: [{ type: "Ready", status: "True", reason: "Reconciled" }] },
    }),
    false
  );
  assert.equal(
    shouldPollUserMe({
      onboarded: true,
      user: {
        ...baseUser,
        conditions: [
          { type: "NamespaceTerminating", status: "True", reason: "Deleting" },
          { type: "Ready", status: "False", reason: "NamespaceTerminating" },
        ],
      },
    }),
    false
  );
});

test("retryAuthQueries clears session expiry and invalidates queries once without duplicate refetch", () => {
  const calls: string[] = [];
  retryAuthQueries(
    {
      invalidateQueries: async () => {
        calls.push("invalidateQueries");
      },
    },
    () => {
      calls.push("clearSessionExpired");
    }
  );
  assert.deepEqual(calls, ["clearSessionExpired", "invalidateQueries"]);
});

test("fetchCurrentUserForQuery rethrows 401, falls back to /auth/me on 404 for un-onboarded admins, and fails closed otherwise", async () => {
  const adminUser = await fetchCurrentUserForQuery({
    getCurrentUser: async () => ({
      name: "u-admin",
      namespace: "u-admin",
      subject: "okta|admin",
      email: "admin@example.com",
      isAdmin: true,
    }),
    getAuthMe: async () => {
      throw new Error("should not call getAuthMe when /v1/users/me succeeds");
    },
  });
  assert.equal(adminUser?.isAdmin, true);

  // Un-onboarded platform admin (404 on /v1/users/me) resolves isAdmin=true from /auth/me.
  const unonboardedAdmin = await fetchCurrentUserForQuery({
    getCurrentUser: async () => {
      throw new ControlPlaneApiError(404, "user not found");
    },
    getAuthMe: async () => ({
      authenticated: true,
      caller: { subject: "okta|admin", email: "admin@example.com" },
      isAdmin: true,
    }),
  });
  assert.equal(unonboardedAdmin?.isAdmin, true);
  assert.equal(unonboardedAdmin?.email, "admin@example.com");

  // Un-onboarded user when /auth/me is unavailable (404) fails closed to null.
  const notOnboarded = await fetchCurrentUserForQuery({
    getCurrentUser: async () => {
      throw new ControlPlaneApiError(404, "not found");
    },
    getAuthMe: async () => {
      throw new ControlPlaneApiError(404, "not found");
    },
  });
  assert.equal(notOnboarded, null);

  await assert.rejects(
    () =>
      fetchCurrentUserForQuery({
        getCurrentUser: async () => {
          throw new SessionExpiredError();
        },
        getAuthMe: async () => ({ authenticated: false, caller: { subject: "" } }),
      }),
    SessionExpiredError
  );

  await assert.rejects(
    () =>
      fetchCurrentUserForQuery({
        getCurrentUser: async () => {
          throw new ControlPlaneApiError(404, "not found");
        },
        getAuthMe: async () => {
          throw new SessionExpiredError();
        },
      }),
    SessionExpiredError
  );
});

test("v1.5 Presets, Health, and Admin fetchers never swallow 401 or 403 into demo fixtures", async () => {
  await assert.rejects(
    () =>
      fetchPresetsForQuery({
        listPresets: async () => {
          throw new SessionExpiredError();
        },
      }),
    SessionExpiredError
  );

  await assert.rejects(
    () =>
      fetchActivitySummaryForQuery({
        getActivitySummary: async () => {
          throw new ControlPlaneApiError(500, "Internal Server Error");
        },
      }),
    (err: unknown) => err instanceof ControlPlaneApiError && err.status === 500
  );

  await assert.rejects(
    () =>
      fetchAdminTeamsForQuery({
        listAdminTeams: async () => {
          throw new ControlPlaneApiError(403, "Forbidden");
        },
      }),
    (err: unknown) => err instanceof ControlPlaneApiError && err.status === 403
  );

  await assert.rejects(
    () =>
      fetchAdminUsersForQuery({
        listAdminUsers: async () => {
          throw new SessionExpiredError();
        },
      }),
    SessionExpiredError
  );
});
