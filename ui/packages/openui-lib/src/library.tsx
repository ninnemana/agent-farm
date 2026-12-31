import {
  action,
  createLibrary,
  defineAction,
  defineComponent,
  useTriggerAction,
} from "@openuidev/react-lang";
import { AlertTriangle, CheckCircle2, Clock, Info } from "lucide-react";
import { z } from "zod";

const copyToClipboard = defineAction({
  name: "CopyToClipboard",
  description: "Copy a command, identifier, or snippet to the user's clipboard.",
  params: z.object({
    text: z.string(),
  }),
});

const TextBlock = defineComponent({
  name: "TextBlock",
  description: "Concise operational explanation paragraph. Keep to 1-3 direct sentences.",
  props: z.object({
    content: z.string(),
  }),
  component: ({ props }) => (
    <p className="text-sm leading-relaxed text-foreground">{props.content}</p>
  ),
});

const Callout = defineComponent({
  name: "Callout",
  description:
    "Status callout banner. tone: 'success' for passing checks, 'error' for failures, 'warning' for risks/quotas, 'info' for neutral status.",
  props: z.object({
    tone: z.enum(["info", "success", "warning", "error"]),
    title: z.string(),
    body: z.string(),
  }),
  component: ({ props }) => {
    const toneStyles = {
      success:
        "border-status-ready-border bg-status-ready-bg text-status-ready",
      error:
        "border-status-failed-border bg-status-failed-bg text-status-failed",
      warning:
        "border-status-provisioning-border bg-status-provisioning-bg text-status-provisioning",
      info: "border-border bg-muted text-foreground",
    }[props.tone];

    const Icon = {
      success: CheckCircle2,
      error: AlertTriangle,
      warning: Clock,
      info: Info,
    }[props.tone];

    return (
      <div
        role="note"
        className={`rounded-md border px-3 py-2.5 text-xs ${toneStyles}`}
      >
        <div className="flex items-center gap-1.5 font-semibold">
          <Icon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          <span>{props.title}</span>
        </div>
        <p className="mt-1 leading-relaxed">{props.body}</p>
      </div>
    );
  },
});

const StatusItem = defineComponent({
  name: "StatusItem",
  description:
    "Single check, test result, or reconcile step. state: 'pass', 'fail', or 'pending'. detail is short metadata (duration, error summary).",
  props: z.object({
    state: z.enum(["pass", "fail", "pending"]),
    label: z.string(),
    detail: z.string().optional(),
  }),
  component: ({ props }) => {
    const badge = {
      pass: {
        cls: "text-status-ready",
        text: "PASS",
        Icon: CheckCircle2,
      },
      fail: {
        cls: "text-status-failed",
        text: "FAIL",
        Icon: AlertTriangle,
      },
      pending: {
        cls: "text-status-provisioning",
        text: "PENDING",
        Icon: Clock,
      },
    }[props.state];

    return (
      <li className="flex items-start justify-between gap-3 border-b border-border py-2 last:border-b-0">
        <div className="min-w-0">
          <div className="flex items-center gap-1.5 font-mono text-[13px] text-foreground">
            <badge.Icon
              className={`h-3.5 w-3.5 shrink-0 ${badge.cls}`}
              aria-hidden="true"
            />
            <span className="truncate">{props.label}</span>
          </div>
          {props.detail ? (
            <div className="mt-0.5 pl-5 text-xs text-muted-foreground">
              {props.detail}
            </div>
          ) : null}
        </div>
        <span className={`shrink-0 font-mono text-xs font-medium ${badge.cls}`}>
          {badge.text}
        </span>
      </li>
    );
  },
});

const StatusList = defineComponent({
  name: "StatusList",
  description: "Flat divider-separated list of test results, checks, or reconcile steps.",
  props: z.object({
    items: z.array(StatusItem.ref),
  }),
  component: ({ props, renderNode }) => (
    <ul className="border-t border-border">{renderNode(props.items)}</ul>
  ),
});

const KeyValue = defineComponent({
  name: "KeyValue",
  description: "Single labeled operational metric or metadata row.",
  props: z.object({
    label: z.string(),
    value: z.string(),
  }),
  component: ({ props }) => (
    <div className="flex items-baseline justify-between gap-4 border-b border-border py-1.5 text-xs last:border-b-0">
      <span className="text-muted-foreground">{props.label}</span>
      <span className="font-mono text-[13px] text-foreground tabular-nums">
        {props.value}
      </span>
    </div>
  ),
});

const KeyValueList = defineComponent({
  name: "KeyValueList",
  description: "Compact key-value summary table for diffs, counts, or sandbox metadata.",
  props: z.object({
    items: z.array(KeyValue.ref),
  }),
  component: ({ props, renderNode }) => (
    <div className="border-t border-border">{renderNode(props.items)}</div>
  ),
});

const CodeBlock = defineComponent({
  name: "CodeBlock",
  description: "Monospace shell command, diff snippet, or config block.",
  props: z.object({
    language: z.string(),
    code: z.string(),
  }),
  component: ({ props }) => (
    <div className="overflow-hidden rounded-md border border-border bg-surface-chrome">
      <div className="flex items-center justify-between border-b border-border px-3 py-1 text-xs text-muted-foreground">
        <span className="font-mono">{props.language}</span>
      </div>
      <pre className="overflow-x-auto p-3 font-mono text-[13px] leading-snug text-foreground">
        <code>{props.code}</code>
      </pre>
    </div>
  ),
});

const ActionButton = defineComponent({
  name: "ActionButton",
  description:
    "Follow-up action button. variant: 'primary' for the single recommended next step, 'secondary' for optional actions like copying commands.",
  props: z.object({
    label: z.string(),
    variant: z.enum(["primary", "secondary"]),
    onClick: action(),
  }),
  component: ({ props }) => {
    const triggerAction = useTriggerAction();
    const cls =
      props.variant === "primary"
        ? "bg-primary text-primary-foreground hover:bg-primary-hover border-transparent"
        : "bg-card text-foreground border-input hover:bg-muted";

    return (
      <button
        type="button"
        onClick={() => triggerAction(props.label, undefined, props.onClick)}
        className={`inline-flex h-8 cursor-pointer items-center justify-center rounded-md border px-3 text-[13px] font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring ${cls}`}
      >
        {props.label}
      </button>
    );
  },
});

const ActionRow = defineComponent({
  name: "ActionRow",
  description: "Horizontal group of 1-3 follow-up action buttons.",
  props: z.object({
    actions: z.array(ActionButton.ref),
  }),
  component: ({ props, renderNode }) => (
    <div className="flex flex-wrap items-center gap-2 pt-1">
      {renderNode(props.actions)}
    </div>
  ),
});

const Stack = defineComponent({
  name: "Stack",
  description: "Root vertical container for an Agent Farm chat response.",
  props: z.object({
    children: z.array(
      z.union([
        TextBlock.ref,
        Callout.ref,
        StatusList.ref,
        KeyValueList.ref,
        CodeBlock.ref,
        ActionRow.ref,
      ])
    ),
  }),
  component: ({ props, renderNode }) => (
    <div className="grid gap-3">{renderNode(props.children)}</div>
  ),
});

export const agentFarmChatLibrary = createLibrary({
  id: "agent-farm-chat",
  root: "Stack",
  components: [
    Stack,
    TextBlock,
    Callout,
    StatusList,
    StatusItem,
    KeyValueList,
    KeyValue,
    CodeBlock,
    ActionRow,
    ActionButton,
  ],
  actions: [copyToClipboard],
});

export { agentFarmChatLibrary as library };
