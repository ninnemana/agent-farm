import type {
  ActivitySummaryResponse,
  AdminUserSummary,
  PresetDetail,
  TeamSummary,
} from "./client.ts";
import type { Sandbox } from "./types.ts";

export const FULL_USER_NAMESPACE = "u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d";

export const INITIAL_SANDBOXES: Sandbox[] = [
  {
    id: "ml-eval",
    ownerHandle: "alex",
    namespace: FULL_USER_NAMESPACE,
    profile: "python-ml",
    rawPhase: "Failed",
    repoDisplay: "org/ml@exp",
    expiresIn: "4h",
    expiresUrgent: true,
    requestId: "req_7f3c9a1e2b4d6f80",
    gatewayKeyRef: "agw-sbx-9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d",
    resourcesSummary: "4 CPU · 8Gi · Retain",
    generation: 2,
    observedGeneration: 2,
    diagnosis: {
      title: "Compute/PVC quota exhausted (QuotaExceeded)",
      body: "Namespace memory/PVC ResourceQuota blocked upstream Sandbox creation while legacy-etl finalizer holds capacity (up to 5 min).",
      severity: "error",
      remediationLabel: "Show Idle & Terminating",
      remediationFilter: "idle",
    },
    conditions: [
      { type: "NamespaceReady", label: "User namespace ready", status: "True", reason: "Created", lastTransitionTime: "3d ago" },
      { type: "ProfileValid", label: "Profile contract valid", status: "True", reason: "ContractSatisfied", lastTransitionTime: "6m ago" },
      { type: "CredentialsSynced", label: "MCP credentials synced", status: "True", reason: "ExternalSecretReady", lastTransitionTime: "5m ago" },
      { type: "GatewayKeyReady", label: "LLM gateway key issued", status: "True", reason: "KeyIssued", lastTransitionTime: "5m ago" },
      { type: "PresetsReady", label: "Presets bundle synced", status: "True", reason: "ConfigMapReady", lastTransitionTime: "5m ago" },
      { type: "Ready", label: "Upstream Sandbox pod blocked", status: "False", reason: "QuotaExceeded (retry 2)", lastTransitionTime: "1m ago", observedGeneration: 2 },
    ],
  },
  {
    id: "payments-api",
    ownerHandle: "alex",
    namespace: FULL_USER_NAMESPACE,
    profile: "terminal",
    rawPhase: "Ready",
    repoDisplay: "org/payments@main",
    expiresIn: "2d 14h",
    requestId: "req_4c1d88a0f3b9e201",
    gatewayKeyRef: "agw-sbx-3e1c4a908d22f107a8b3e1920c4d5e6f",
    resourcesSummary: "4 CPU · 8Gi · Recreate",
    generation: 3,
    observedGeneration: 3,
    conditions: [
      { type: "NamespaceReady", label: "User namespace ready", status: "True", reason: "Created", lastTransitionTime: "3d ago" },
      { type: "ProfileValid", label: "Profile contract valid", status: "True", reason: "ContractSatisfied", lastTransitionTime: "10h ago" },
      { type: "CredentialsSynced", label: "MCP credentials synced", status: "True", reason: "ExternalSecretReady", lastTransitionTime: "10h ago" },
      { type: "GatewayKeyReady", label: "LLM gateway key issued", status: "True", reason: "KeyIssued", lastTransitionTime: "10h ago" },
      { type: "PresetsReady", label: "Presets bundle synced", status: "True", reason: "ConfigMapReady", lastTransitionTime: "10h ago" },
      { type: "Ready", label: "Sandbox ready (URL port 7681)", status: "True", reason: "SandboxReady", lastTransitionTime: "10h ago", observedGeneration: 3 },
    ],
  },
  {
    id: "k8s-upgrade",
    ownerHandle: "alex",
    namespace: FULL_USER_NAMESPACE,
    profile: "claude-swe",
    rawPhase: "Pending",
    repoDisplay: "org/infra@v1.36",
    expiresIn: "2d 23h",
    requestId: "req_91f02a8c4e1209ab",
    gatewayKeyRef: "Pending (waits on credentials)",
    resourcesSummary: "4 CPU · 8Gi · Recreate",
    generation: 2,
    observedGeneration: 1,
    diagnosis: {
      title: "Reconciling gen 2 (observed 1)",
      body: "Waiting on ExternalSecret sync before issuing GatewayKey (Step 4 → Step 5). Polling every 3s.",
      severity: "info",
      remediationLabel: "Show Provisioning Only",
      remediationFilter: "provisioning",
    },
    conditions: [
      { type: "NamespaceReady", label: "User namespace ready", status: "True", reason: "Created", lastTransitionTime: "3d ago" },
      { type: "ProfileValid", label: "Profile contract valid", status: "True", reason: "ContractSatisfied", lastTransitionTime: "40s ago" },
      { type: "CredentialsSynced", label: "Syncing MCP credentials", status: "Unknown", reason: "Pending (retry 1)", lastTransitionTime: "12s ago" },
      { type: "GatewayKeyReady", label: "Waiting to issue GatewayKey", status: "False", reason: "WaitingOnCredentials", lastTransitionTime: "12s ago" },
      { type: "PresetsReady", label: "Presets bundle pending", status: "False", reason: "WaitingOnDependencies", lastTransitionTime: "12s ago" },
      { type: "Ready", label: "Waiting for sandbox pod", status: "False", reason: "WaitingForDependencies", lastTransitionTime: "12s ago", observedGeneration: 1 },
    ],
  },
  {
    id: "docs-search",
    ownerHandle: "alex",
    namespace: FULL_USER_NAMESPACE,
    profile: "terminal",
    rawPhase: "Suspended",
    repoDisplay: "—",
    expiresIn: "18h",
    requestId: "req_44d81b20a9f177c2",
    gatewayKeyRef: "agw-sbx-1a0d55e8b219c0447f8a91b2c3d4e5f6",
    resourcesSummary: "2 CPU · 4Gi · Recreate",
    generation: 4,
    observedGeneration: 4,
    conditions: [
      { type: "NamespaceReady", label: "User namespace ready", status: "True", reason: "Created", lastTransitionTime: "3d ago" },
      { type: "ProfileValid", label: "Profile contract valid", status: "True", reason: "ContractSatisfied", lastTransitionTime: "1d ago" },
      { type: "CredentialsSynced", label: "MCP credentials synced", status: "True", reason: "ExternalSecretReady", lastTransitionTime: "1d ago" },
      { type: "GatewayKeyReady", label: "LLM gateway key issued", status: "True", reason: "KeyIssued", lastTransitionTime: "1d ago" },
      { type: "PresetsReady", label: "Presets bundle synced", status: "True", reason: "ConfigMapReady", lastTransitionTime: "1d ago" },
      { type: "Ready", label: "Operating mode suspended", status: "False", reason: "Suspended (workspace retained)", lastTransitionTime: "4h ago", observedGeneration: 4 },
    ],
  },
  {
    id: "legacy-etl",
    ownerHandle: "alex",
    namespace: FULL_USER_NAMESPACE,
    profile: "python-ml",
    rawPhase: "Deleting",
    deletionTimestamp: "2026-12-30T14:55:00Z",
    repoDisplay: "org/etl@old",
    expiresIn: "~1m left",
    requestId: "req_8b00e4d211c930f4",
    gatewayKeyRef: "agw-sbx-8f12c904e31a00bc9912ab34cd56ef78 (deleting)",
    resourcesSummary: "Finalizer cleanup · ~1m left",
    generation: 1,
    observedGeneration: 1,
    diagnosis: {
      title: "Terminating — holds 1 quota slot",
      body: "Finalizer cleanup: GatewayKey → presets ConfigMap & legacy-etl-mcp ExternalSecret → upstream Sandbox (bounded 5m timeout).",
      severity: "info",
    },
    conditions: [
      { type: "Ready", label: "Deletion in progress", status: "False", reason: "Terminating (finalizers running)", lastTransitionTime: "3m ago", observedGeneration: 1 },
    ],
  },
];

/**
 * Sample streaming OpenUI Lang responses matching @agent-farm/openui-lib.
 * Used for offline/mock chat testing before live SendAgentMessage streaming is wired.
 */
export const SAMPLE_OPENUI_TEST_REPORT = [
  'root = Stack([intro, summary, checks, cmd, actions])',
  'intro = TextBlock("Ran go test ./internal/controller/... inside payments-api. 2 of 18 tests failed on webhook validation.")',
  'summary = Callout("error", "2 controller tests failed", "TestKennelWebhookEnvPrefix and TestQuotaPreCheck failed after the v1alpha1 CRD update.")',
  'checks = StatusList([c1, c2, c3])',
  'c1 = StatusItem("pass", "TestKennelReconcileHappyPath", "124ms · SandboxReady")',
  'c2 = StatusItem("fail", "TestKennelWebhookEnvPrefix", "Expected AGENTFARM_TOKEN rejection")',
  'c3 = StatusItem("fail", "TestQuotaPreCheck", "Terminating Kennel not counted in pre-check")',
  'cmd = CodeBlock("bash", "go test -v ./internal/controller -run \'TestKennelWebhookEnvPrefix|TestQuotaPreCheck\'")',
  'actions = ActionRow([a1, a2])',
  'a1 = ActionButton("Patch webhook & re-run", "primary", @ToAssistant("Patch TestKennelWebhookEnvPrefix and TestQuotaPreCheck and re-run go test"))',
  'a2 = ActionButton("Copy test command", "secondary", @CopyToClipboard("go test -v ./internal/controller -run \'TestKennelWebhookEnvPrefix|TestQuotaPreCheck\'"))',
].join("\n");

export const SAMPLE_OPENUI_FOLLOWUP = [
  'root = Stack([intro, ok, diff, actions])',
  'intro = TextBlock("Applied both fixes and re-ran the controller test suite.")',
  'ok = Callout("success", "18 / 18 tests passing", "AGENTFARM_ prefix is now blocked in kennel_webhook.go and terminating Kennels are included in quota pre-checks.")',
  'diff = KeyValueList([k1, k2, k3])',
  'k1 = KeyValue("Files modified", "2 (kennel_webhook.go, quota.go)")',
  'k2 = KeyValue("Test duration", "1.42s")',
  'k3 = KeyValue("Branch", "org/payments@main")',
  'actions = ActionRow([b1])',
  'b1 = ActionButton("Show git diff", "secondary", @ToAssistant("Show git diff for kennel_webhook.go and quota.go"))',
].join("\n");

export const BUILTIN_OPENUI_PRESET_ID = "00000000-0000-4000-8000-000000000001";

export const INITIAL_PRESETS: PresetDetail[] = [
  {
    id: BUILTIN_OPENUI_PRESET_ID,
    kind: "persona",
    name: "Agent Farm OpenUI Chat",
    description:
      "Built-in read-only system prompt for generative OpenUI sandbox chat responses.",
    scope: "builtin",
    builtIn: true,
    updatedAt: "2026-12-01T00:00:00Z",
    content:
      "You are Agent Farm OpenUI Chat. Respond using concise OpenUI Lang components (Stack, TextBlock, Callout, StatusList, CodeBlock, KeyValueList, ActionRow) grounded in real sandbox outputs.",
  },
  {
    id: "7f42a9d0-1b2c-4e3f-9a10-223344556677",
    kind: "persona",
    name: "Principal Go Systems Engineer",
    description: "Strict concurrency, Kubernetes controller-runtime, and race-safety persona.",
    scope: "team",
    owner: "okta|alex",
    team: "platform",
    updatedAt: "2026-12-29T18:10:00Z",
    content:
      "Prioritize minimal diffs, race-free Go code, explicit error wrapping, and fail-closed authorization checks.",
  },
  {
    id: "2c91b4e1-8d3a-4c11-8f20-998877665544",
    kind: "skill",
    name: "Kubernetes envtest Verification",
    description: "Runs targeted controller tests with envtest and reports structured failures.",
    scope: "personal",
    owner: "okta|alex",
    updatedAt: "2026-12-30T09:30:00Z",
    content:
      "Before proposing a controller change, run `go test -race ./internal/controller/...` and summarize exact condition transitions.",
  },
  {
    id: "9d31c7f2-5e4b-4b22-a130-112233445566",
    kind: "skill",
    name: "SQL Migration Reviewer",
    description: "Checks zero-downtime Postgres migration safety and lock impacts.",
    scope: "team",
    owner: "okta|alex",
    team: "platform",
    updatedAt: "2026-12-28T14:05:00Z",
    content:
      "Flag blocking table locks, non-concurrent index creation, and missing rollback steps.",
  },
  {
    id: "4a88e5b3-6f1d-4d33-b240-667788990011",
    kind: "guardrail",
    name: "Zero Secret Echoing",
    description: "Forbids printing tokens, DSN passwords, or API keys in terminal or chat output.",
    scope: "team",
    owner: "okta|alex",
    team: "platform",
    updatedAt: "2026-12-30T11:45:00Z",
    content:
      "Never echo bearer tokens, af_k_ keys, agw_sk_ keys, or secret environment variables into logs, diffs, or assistant responses.",
  },
];

export const INITIAL_ACTIVITY_SUMMARY: ActivitySummaryResponse = {
  scope: "namespace",
  quota: {
    used: 5,
    active: 4,
    terminating: 1,
    limit: 5,
  },
  stuckDependencies: [
    { dependency: "CredentialsSynced", count: 1 },
    { dependency: "GatewayKeyReady", count: 1 },
    { dependency: "PresetsReady", count: 1 },
  ],
  generatedAt: "2026-12-30T15:00:00Z",
  events: [
    {
      timestamp: "2026-12-30T14:59:10Z",
      namespace: FULL_USER_NAMESPACE,
      sandboxName: "ml-eval",
      reason: "QuotaExceeded",
      message:
        "Namespace memory/PVC ResourceQuota blocked upstream Sandbox creation while legacy-etl finalizer holds capacity.",
      requestID: "req_7f3c9a1e2b4d6f80",
      source: "condition:Ready",
    },
    {
      timestamp: "2026-12-30T14:58:42Z",
      namespace: FULL_USER_NAMESPACE,
      sandboxName: "k8s-upgrade",
      reason: "BackendAuthExpired",
      message:
        "ExternalSecret sync retry 1 waiting on refreshed user-credentials secretRef (credentials [REDACTED]).",
      requestID: "req_91f02a8c4e1209ab",
      source: "condition:CredentialsSynced",
    },
    {
      timestamp: "2026-12-30T14:55:12Z",
      namespace: FULL_USER_NAMESPACE,
      sandboxName: "legacy-etl",
      reason: "Terminating",
      message:
        "Finalizer cleanup in progress: GatewayKey -> presets ConfigMap & ExternalSecret -> upstream Sandbox.",
      requestID: "req_8b00e4d211c930f4",
      source: "kennel-operator",
    },
    {
      timestamp: "2026-12-30T12:15:00Z",
      namespace: FULL_USER_NAMESPACE,
      sandboxName: "payments-api",
      reason: "SandboxReady",
      message: "Sandbox pod and gateway key ready on port 7681.",
      requestID: "req_4c1d88a0f3b9e201",
      source: "condition:Ready",
    },
  ],
};

export const INITIAL_ADMIN_TEAMS: TeamSummary[] = [
  {
    name: "platform",
    members: ["alex@company.com", "sam@company.com", "priya@company.com"],
    leadGroups: ["team-leads:platform"],
    budgetNotes: "5 sandboxes/user · 4 CPU / 8Gi cap",
    updatedAt: "2026-12-29T16:00:00Z",
  },
  {
    name: "ml-infra",
    members: ["jordan@company.com", "maya@company.com"],
    leadGroups: ["team-leads:ml-infra"],
    budgetNotes: "5 sandboxes/user · python-ml priority profile",
    updatedAt: "2026-12-27T11:20:00Z",
  },
];

export const INITIAL_ADMIN_USERS: AdminUserSummary[] = [
  {
    name: FULL_USER_NAMESPACE,
    email: "alex@company.com",
    displayName: "Alex Rivera",
    team: "platform",
    namespace: FULL_USER_NAMESPACE,
    activeSandboxes: 4,
    terminatingSandboxes: 1,
    terminatingSeconds: 0,
    blockingKennels: [],
    blockingFinalizers: [],
    conditions: [
      { type: "NamespaceReady", status: "True", reason: "Created", lastTransitionTime: "2026-12-20T09:00:00Z" },
      { type: "NamespaceTerminating", status: "False", reason: "Active", lastTransitionTime: "2026-12-20T09:00:00Z" },
      { type: "Ready", status: "True", reason: "UserReady", lastTransitionTime: "2026-12-20T09:00:05Z" },
    ],
  },
  {
    name: "u-4c8d2a91e5f70123456789abcdef0123",
    email: "sam@company.com",
    displayName: "Sam Chen",
    team: "platform",
    namespace: "u-4c8d2a91e5f70123456789abcdef0123",
    activeSandboxes: 0,
    terminatingSandboxes: 1,
    terminatingSeconds: 245,
    blockingKennels: ["legacy-runner"],
    blockingFinalizers: [
      "control-plane.agentfarm.dev/user-cleanup",
      "control-plane.agentfarm.dev/kennel-cleanup",
      "kubernetes",
    ],
    conditions: [
      { type: "NamespaceReady", status: "False", reason: "Terminating", lastTransitionTime: "2026-12-30T14:55:55Z" },
      {
        type: "NamespaceTerminating",
        status: "True",
        reason: "WaitingForKennels",
        message: "waiting for 1 Kennel(s) to finish deleting",
        lastTransitionTime: "2026-12-30T14:55:55Z",
      },
      { type: "Ready", status: "False", reason: "Terminating", lastTransitionTime: "2026-12-30T14:55:55Z" },
    ],
  },
  {
    name: "u-7a1e5b9c3d2f8a4b6c0e1d2f3a4b5c6d",
    email: "jordan@company.com",
    displayName: "Jordan Patel",
    team: "ml-infra",
    namespace: "u-7a1e5b9c3d2f8a4b6c0e1d2f3a4b5c6d",
    activeSandboxes: 2,
    terminatingSandboxes: 0,
    terminatingSeconds: 0,
    blockingKennels: [],
    blockingFinalizers: [],
    conditions: [
      { type: "NamespaceReady", status: "True", reason: "Created", lastTransitionTime: "2026-12-18T12:00:00Z" },
      { type: "NamespaceTerminating", status: "False", reason: "Active", lastTransitionTime: "2026-12-18T12:00:00Z" },
      { type: "Ready", status: "True", reason: "UserReady", lastTransitionTime: "2026-12-18T12:00:02Z" },
    ],
  },
];
