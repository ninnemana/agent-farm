import {
  formatScopedHandle,
  normalizeKennelPhase,
  SAMPLE_OPENUI_FOLLOWUP,
  SAMPLE_OPENUI_TEST_REPORT,
  SessionExpiredError,
  type Sandbox,
} from "@agent-farm/core";
import { ArrowLeft, Send, Square } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { controlPlaneClient } from "../hooks/useControlPlane.ts";
import { OpenUIReply } from "./OpenUIReply.tsx";
import { PhaseBadge } from "./PhaseBadge.tsx";

interface ChatMessage {
  id: string;
  role: "user" | "assistant";
  content: string;
  isStreaming?: boolean;
}

interface SandboxChatProps {
  sandbox: Sandbox;
  dataMode?: "live" | "demo";
  onSessionExpired?: () => void;
  onBack: () => void;
  onNotify: (message: string, tone?: "info" | "error") => void;
}

export function SandboxChat({
  sandbox,
  dataMode = "demo",
  onSessionExpired,
  onBack,
  onNotify,
}: SandboxChatProps) {
  const phase = normalizeKennelPhase(sandbox.rawPhase, sandbox.deletionTimestamp);
  const [messages, setMessages] = useState<ChatMessage[]>(() =>
    dataMode === "live"
      ? []
      : [
          {
            id: "m1",
            role: "user",
            content: "Run go test ./internal/controller/... and summarize any failures.",
          },
          {
            id: "m2",
            role: "assistant",
            content: SAMPLE_OPENUI_TEST_REPORT,
            isStreaming: false,
          },
        ]
  );
  const [draft, setDraft] = useState("");
  const [streamingId, setStreamingId] = useState<string | null>(null);
  const streamTimerRef = useRef<number | null>(null);
  const abortControllerRef = useRef<AbortController | null>(null);

  useEffect(() => {
    return () => {
      if (streamTimerRef.current) window.clearInterval(streamTimerRef.current);
      abortControllerRef.current?.abort();
    };
  }, [sandbox.id, sandbox.namespace]);

  const stopStream = () => {
    if (abortControllerRef.current) {
      abortControllerRef.current.abort();
      abortControllerRef.current = null;
    }
    if (streamTimerRef.current) {
      window.clearInterval(streamTimerRef.current);
      streamTimerRef.current = null;
    }
    setMessages((prev) =>
      prev.map((m) => (m.isStreaming ? { ...m, isStreaming: false } : m))
    );
    setStreamingId(null);
    onNotify("Stopped agent stream (partial output preserved)");
  };

  const sendMessage = (text: string) => {
    const trimmed = text.trim();
    if (!trimmed || phase !== "ready" || streamingId) return;

    const userMsg: ChatMessage = {
      id: `u-${Date.now()}`,
      role: "user",
      content: trimmed,
    };
    const replyId = `a-${Date.now() + 1}`;

    setMessages((prev) => [
      ...prev,
      userMsg,
      { id: replyId, role: "assistant", content: "", isStreaming: true },
    ]);
    setDraft("");
    setStreamingId(replyId);

    if (dataMode === "live") {
      const controller = new AbortController();
      abortControllerRef.current = controller;

      controlPlaneClient
        .streamChat(sandbox.id, trimmed, {
          namespace: sandbox.namespace,
          signal: controller.signal,
          onChunk: (chunk) => {
            setMessages((prev) =>
              prev.map((m) =>
                m.id === replyId ? { ...m, content: m.content + chunk } : m
              )
            );
          },
        })
        .catch((err: unknown) => {
          if (err instanceof Error && err.name === "AbortError") {
            return;
          }
          if (err instanceof SessionExpiredError) {
            onSessionExpired?.();
            setDraft((cur) => cur || trimmed);
            setMessages((prev) =>
              prev.filter((m) => m.id !== userMsg.id && m.id !== replyId)
            );
            return;
          }
          onNotify(err instanceof Error ? err.message : "Chat stream failed", "error");
          setMessages((prev) =>
            prev.map((m) =>
              m.id === replyId && !m.content
                ? { ...m, content: "Unable to complete response from sandbox chat.", isStreaming: false }
                : m.id === replyId
                  ? { ...m, isStreaming: false }
                  : m
            )
          );
        })
        .finally(() => {
          if (abortControllerRef.current === controller) {
            abortControllerRef.current = null;
          }
          setMessages((prev) =>
            prev.map((m) => (m.id === replyId ? { ...m, isStreaming: false } : m))
          );
          setStreamingId((cur) => (cur === replyId ? null : cur));
        });
      return;
    }

    const fullReply = trimmed.toLowerCase().includes("diff")
      ? "Plain-text fallback reply: git diff shows 14 insertions in internal/webhook/v1alpha1/kennel_webhook.go and 6 insertions in internal/controlplane/quota.go."
      : SAMPLE_OPENUI_FOLLOWUP;

    const lines = fullReply.split("\n");
    let idx = 0;
    streamTimerRef.current = window.setInterval(() => {
      idx += 1;
      const slice = lines.slice(0, idx).join("\n");
      const done = idx >= lines.length;
      setMessages((prev) =>
        prev.map((m) =>
          m.id === replyId ? { ...m, content: slice, isStreaming: !done } : m
        )
      );
      if (done && streamTimerRef.current) {
        window.clearInterval(streamTimerRef.current);
        streamTimerRef.current = null;
        setStreamingId(null);
      }
    }, 110);
  };

  const handleCopy = async (value: string) => {
    try {
      await navigator.clipboard.writeText(value);
      onNotify("Copied snippet to clipboard");
    } catch {
      onNotify("Clipboard unavailable; select and copy manually", "error");
    }
  };

  return (
    <section
      aria-label={`Chat workspace for ${sandbox.id}`}
      className="flex flex-1 flex-col bg-card"
    >
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border px-4 py-3">
        <div className="flex items-center gap-3">
          <button
            type="button"
            onClick={onBack}
            className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-md border border-input bg-card px-2.5 text-xs font-medium text-foreground hover:bg-muted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
          >
            <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
            <span>Sandboxes</span>
          </button>
          <div>
            <div className="flex items-center gap-2">
              <h2 className="text-[15px] font-semibold text-foreground">
                {sandbox.id}
              </h2>
              <PhaseBadge phase={phase} />
            </div>
            <p className="font-mono text-xs text-muted-foreground">
              {formatScopedHandle(sandbox)} · OpenUI Generative Chat (self-hosted)
            </p>
          </div>
        </div>
      </div>

      {phase !== "ready" ? (
        <div className="m-4 rounded-md border border-status-provisioning-border bg-status-provisioning-bg p-4 text-xs text-status-provisioning">
          <p className="font-semibold">
            Chat requires Ready phase (current: {sandbox.rawPhase})
          </p>
          <p className="mt-1">
            Resume or resolve reconcile blockers in the Why inspector before
            sending messages via /v1 SendAgentMessage.
          </p>
        </div>
      ) : (
        <>
          <div className="flex-1 space-y-4 overflow-y-auto p-4">
            {messages.map((msg) => (
              <article
                key={msg.id}
                className={
                  msg.role === "user"
                    ? "ml-auto max-w-2xl rounded-lg border border-border bg-muted px-3.5 py-2.5"
                    : "max-w-3xl rounded-lg border border-border bg-card p-4"
                }
              >
                <div className="mb-1.5 text-xs font-medium text-muted-foreground">
                  {msg.role === "user" ? "You" : `${sandbox.id} agent`}
                </div>
                {msg.role === "user" ? (
                  <p className="text-sm text-foreground">{msg.content}</p>
                ) : (
                  <OpenUIReply
                    text={msg.content}
                    isStreaming={Boolean(msg.isStreaming)}
                    onFollowUp={(prompt) => sendMessage(prompt)}
                    onCopy={(val) => void handleCopy(val)}
                  />
                )}
              </article>
            ))}
          </div>

          <form
            onSubmit={(e) => {
              e.preventDefault();
              sendMessage(draft);
            }}
            className="flex items-center gap-2 border-t border-border bg-surface-chrome p-3"
          >
            <label htmlFor="chatComposer" className="sr-only">
              Message {sandbox.id}
            </label>
            <input
              id="chatComposer"
              type="text"
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              placeholder={`Message ${sandbox.id} (try clicking an OpenUI action or typing "diff")…`}
              className="h-9 flex-1 rounded-md border border-input bg-card px-3 text-sm text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
            />
            {streamingId ? (
              <button
                type="button"
                onClick={stopStream}
                className="inline-flex h-9 cursor-pointer items-center gap-1.5 rounded-md border border-status-failed bg-card px-3 text-xs font-medium text-status-failed hover:bg-status-failed-bg"
              >
                <Square className="h-3.5 w-3.5" aria-hidden="true" />
                <span>Stop</span>
              </button>
            ) : (
              <button
                type="submit"
                className="inline-flex h-9 cursor-pointer items-center gap-1.5 rounded-md bg-primary px-3 text-xs font-medium text-primary-foreground hover:bg-primary-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
              >
                <Send className="h-3.5 w-3.5" aria-hidden="true" />
                <span>Send</span>
              </button>
            )}
          </form>
        </>
      )}
    </section>
  );
}
