import { agentFarmChatLibrary } from "@agent-farm/openui-lib";
import {
  BuiltinActionType,
  parseMessage,
  Renderer,
  type ActionEvent,
} from "@openuidev/react-lang";
import { useState } from "react";

interface OpenUIReplyProps {
  text: string;
  isStreaming: boolean;
  onFollowUp: (prompt: string) => void;
  onCopy: (text: string) => void;
}

export function OpenUIReply({
  text,
  isStreaming,
  onFollowUp,
  onCopy,
}: OpenUIReplyProps) {
  const [hasUI, setHasUI] = useState(true);

  const handleAction = (event: ActionEvent) => {
    if (event.type === BuiltinActionType.ContinueConversation) {
      const next = event.humanFriendlyMessage || String(event.params?.message ?? "");
      if (next) onFollowUp(next);
    } else if (event.type === BuiltinActionType.OpenUrl) {
      const url = String(event.params?.url ?? "");
      if (url.startsWith("https://")) {
        window.open(url, "_blank", "noopener,noreferrer");
      }
    } else if (event.type === "CopyToClipboard") {
      onCopy(String(event.params?.text ?? ""));
    }
  };

  return (
    <div>
      <Renderer
        response={text}
        library={agentFarmChatLibrary}
        isStreaming={isStreaming}
        onAction={handleAction}
        onParseResult={(result) => setHasUI(Boolean(result?.root))}
      />
      {!hasUI && !isStreaming ? (
        <p className="whitespace-pre-wrap text-sm leading-relaxed text-foreground">
          {parseMessage(text).content}
        </p>
      ) : null}
    </div>
  );
}
