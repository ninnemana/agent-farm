export type AppRoute =
  | { view: "sandboxes" }
  | { view: "new" }
  | { view: "chat"; sandboxId?: string; namespace?: string }
  | { view: "connect"; sandboxId: string; namespace?: string }
  | { view: "keys" }
  | { view: "onboarding" }
  | { view: "settings" }
  | { view: "presets" }
  | { view: "health" }
  | { view: "admin-teams" };

export function parseRoute(pathname: string, search = ""): AppRoute {
  const clean = pathname.replace(/\/+$/, "") || "/";
  const params = new URLSearchParams(search);
  const tab = params.get("tab");

  if (clean === "/") return { view: "sandboxes" };
  if (clean === "/new") return { view: "new" };
  if (clean === "/chat") return { view: "chat", sandboxId: params.get("sandbox") || undefined };
  if (clean === "/keys") return { view: "keys" };
  if (clean === "/onboarding") return { view: "onboarding" };
  if (clean === "/settings") return { view: "settings" };
  if (clean === "/presets") return { view: "presets" };
  if (clean === "/health") return { view: "health" };
  if (clean === "/admin/teams") return { view: "admin-teams" };

  const parts = clean.split("/").filter(Boolean);
  if (parts[0] === "sandboxes" && parts.length === 2) {
    const sandboxId = decodeURIComponent(parts[1]);
    return tab === "connect"
      ? { view: "connect", sandboxId }
      : { view: "chat", sandboxId };
  }
  if (parts[0] === "sandboxes" && parts.length === 3) {
    const namespace = decodeURIComponent(parts[1]);
    const sandboxId = decodeURIComponent(parts[2]);
    return tab === "connect"
      ? { view: "connect", sandboxId, namespace }
      : { view: "chat", sandboxId, namespace };
  }

  return { view: "sandboxes" };
}

export function routeToPath(route: AppRoute): string {
  switch (route.view) {
    case "sandboxes":
      return "/";
    case "new":
      return "/new";
    case "keys":
      return "/keys";
    case "onboarding":
      return "/onboarding";
    case "settings":
      return "/settings";
    case "presets":
      return "/presets";
    case "health":
      return "/health";
    case "admin-teams":
      return "/admin/teams";
    case "chat":
      if (route.sandboxId && route.namespace) {
        return `/sandboxes/${encodeURIComponent(route.namespace)}/${encodeURIComponent(route.sandboxId)}`;
      }
      if (route.sandboxId) {
        return `/sandboxes/${encodeURIComponent(route.sandboxId)}`;
      }
      return "/chat";
    case "connect":
      if (route.namespace) {
        return `/sandboxes/${encodeURIComponent(route.namespace)}/${encodeURIComponent(route.sandboxId)}?tab=connect`;
      }
      return `/sandboxes/${encodeURIComponent(route.sandboxId)}?tab=connect`;
  }
}
