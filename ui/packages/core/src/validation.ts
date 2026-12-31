import { z } from "zod";

const DNS_1123_LABEL = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const GITHUB_REPO_URL = /^https:\/\/github\.com\/[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+(?:\.git)?$/;
export const REQUEST_ID_RE = /^[A-Za-z0-9._:-]+$/;
const POSIX_ENV_NAME = /^[A-Za-z_][A-Za-z0-9_]*$/;
const DIGEST_IMAGE_RE = /@sha256:[0-9a-f]{64}$/;
const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const FORBIDDEN_ENV_PREFIXES = ["ANTHROPIC_", "OPENAI_", "FUBOTIC_", "AGENTFARM_"] as const;

export const requestIdSchema = z
  .string()
  .min(1, "Enter a requestID to look up.")
  .max(128, "requestID must be 128 characters or fewer.")
  .regex(REQUEST_ID_RE, "Only alphanumeric characters and . _ : - are allowed.");

export const sandboxIdSchema = z
  .string()
  .min(1, "Sandbox ID is required.")
  .max(63, "Sandbox ID must be 63 characters or fewer (51 or fewer recommended).")
  .regex(
    DNS_1123_LABEL,
    "Use lowercase letters, numbers, and hyphens only (DNS-1123 label)."
  );

export const createSandboxSchema = z
  .object({
    name: sandboxIdSchema,
    profile: z
      .string()
      .min(1, "Select a SandboxTemplate profile.")
      .regex(DNS_1123_LABEL, "Profile must be a valid DNS-1123 label."),
    displayName: z
      .string()
      .max(64, "Display name must be 64 characters or fewer.")
      .refine((v) => !v.includes("  "), "Display name cannot contain double spaces.")
      .optional()
      .or(z.literal("")),
    repoURL: z
      .string()
      .regex(GITHUB_REPO_URL, "Must be https://github.com/<owner>/<repo>[.git].")
      .optional()
      .or(z.literal("")),
    gitRef: z.string().optional().or(z.literal("")),
    requestID: z
      .string()
      .max(128)
      .regex(REQUEST_ID_RE, "Only alphanumeric characters and . _ : - are allowed.")
      .optional()
      .or(z.literal("")),
    operatingMode: z.enum(["Running", "Suspended"]).default("Running"),
    failedPodPolicy: z.enum(["Recreate", "Retain"]).default("Recreate"),
    deletionPolicy: z.enum(["Delete", "Retain"]).default("Delete"),
    shutdownTime: z.string().datetime().optional().or(z.literal("")),
    mcpServerNames: z
      .array(z.string().regex(DNS_1123_LABEL, "Each MCP server name must be a DNS-1123 label."))
      .max(16, "At most 16 MCP server names are allowed.")
      .default([]),
    presets: z
      .array(z.string().regex(UUID_RE, "Each preset must be a valid UUID."))
      .max(16, "At most 16 presets are allowed.")
      .default([]),
    overrides: z
      .object({
        image: z
          .string()
          .regex(DIGEST_IMAGE_RE, "Custom images must be pinned by @sha256:<64-hex> digest.")
          .optional()
          .or(z.literal("")),
        ports: z
          .array(z.number().int().min(1024).max(65535))
          .max(32, "At most 32 ports are allowed.")
          .default([]),
        env: z.record(z.string(), z.string()).default({}),
        cpu: z.number().min(0.25).max(4, "v1alpha1 limit is 4 CPU.").optional(),
        memoryGi: z.number().min(0.5).max(8, "v1alpha1 limit is 8Gi memory.").optional(),
        workspaceGi: z.number().min(1).max(20, "v1alpha1 limit is 20Gi workspace.").optional(),
        shmGi: z.number().min(0.1).max(2, "v1alpha1 limit is 2Gi /dev/shm.").optional(),
      })
      .optional(),
  })
  .superRefine((val, ctx) => {
    if (val.gitRef && !val.repoURL) {
      ctx.addIssue({
        code: "custom",
        path: ["gitRef"],
        message: "Git ref requires a repository URL.",
      });
    }
    if (val.shutdownTime) {
      const parsed = Date.parse(val.shutdownTime);
      if (Number.isNaN(parsed) || parsed <= Date.now()) {
        ctx.addIssue({
          code: "custom",
          path: ["shutdownTime"],
          message: "Shutdown time must be strictly in the future on create.",
        });
      }
    }
    if (val.overrides?.env) {
      for (const key of Object.keys(val.overrides.env)) {
        if (!POSIX_ENV_NAME.test(key)) {
          ctx.addIssue({
            code: "custom",
            path: ["overrides", "env", key],
            message: `Environment variable "${key}" is not a valid POSIX identifier.`,
          });
        }
        if (FORBIDDEN_ENV_PREFIXES.some((p) => key.startsWith(p))) {
          ctx.addIssue({
            code: "custom",
            path: ["overrides", "env", key],
            message: `Environment variable "${key}" uses a reserved prefix (${FORBIDDEN_ENV_PREFIXES.join(", ")}).`,
          });
        }
      }
    }
  });

export type CreateSandboxInput = z.input<typeof createSandboxSchema>;
