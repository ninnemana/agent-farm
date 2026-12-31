import assert from "node:assert/strict";
import test from "node:test";
import { parseRoute, routeToPath } from "./router.ts";

test("parseRoute handles all v1 routes and deep links", () => {
  assert.deepEqual(parseRoute("/"), { view: "sandboxes" });
  assert.deepEqual(parseRoute("/new"), { view: "new" });
  assert.deepEqual(parseRoute("/keys"), { view: "keys" });
  assert.deepEqual(parseRoute("/onboarding"), { view: "onboarding" });
  assert.deepEqual(parseRoute("/settings"), { view: "settings" });
  assert.deepEqual(parseRoute("/presets"), { view: "presets" });
  assert.deepEqual(parseRoute("/health"), { view: "health" });
  assert.deepEqual(parseRoute("/admin/teams"), { view: "admin-teams" });
  assert.deepEqual(parseRoute("/chat"), { view: "chat", sandboxId: undefined });
  assert.deepEqual(parseRoute("/chat", "?sandbox=payments-api"), {
    view: "chat",
    sandboxId: "payments-api",
  });
  assert.deepEqual(parseRoute("/sandboxes/payments-api"), {
    view: "chat",
    sandboxId: "payments-api",
  });
  assert.deepEqual(parseRoute("/sandboxes/payments-api", "?tab=connect"), {
    view: "connect",
    sandboxId: "payments-api",
  });
  assert.deepEqual(
    parseRoute("/sandboxes/u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d/test-project"),
    {
      view: "chat",
      namespace: "u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d",
      sandboxId: "test-project",
    }
  );
  assert.deepEqual(
    parseRoute(
      "/sandboxes/u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d/test-project",
      "?tab=connect"
    ),
    {
      view: "connect",
      namespace: "u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d",
      sandboxId: "test-project",
    }
  );
  assert.deepEqual(parseRoute("/unknown/route"), { view: "sandboxes" });
});

test("routeToPath round-trips back through parseRoute", () => {
  const routes = [
    { view: "sandboxes" as const },
    { view: "new" as const },
    { view: "keys" as const },
    { view: "onboarding" as const },
    { view: "settings" as const },
    { view: "presets" as const },
    { view: "health" as const },
    { view: "admin-teams" as const },
    { view: "chat" as const, sandboxId: "payments-api" },
    {
      view: "chat" as const,
      namespace: "u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d",
      sandboxId: "test-project",
    },
    { view: "connect" as const, sandboxId: "payments-api" },
    {
      view: "connect" as const,
      namespace: "u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d",
      sandboxId: "test-project",
    },
  ];
  for (const r of routes) {
    const full = routeToPath(r);
    const [pathname, search] = full.split("?");
    assert.deepEqual(parseRoute(pathname, search ? `?${search}` : ""), r);
  }
});
