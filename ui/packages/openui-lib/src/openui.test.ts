import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";
import { createParser, generateSystemPrompt } from "@openuidev/lang-core";
import {
  SAMPLE_OPENUI_FOLLOWUP,
  SAMPLE_OPENUI_TEST_REPORT,
} from "../../core/src/fixtures.ts";
import { agentFarmPromptOptions } from "./prompt-options.ts";

test("openui.spec.json parses Agent Farm OpenUI sample programs with 0 errors", () => {
  const spec = JSON.parse(
    fs.readFileSync(new URL("../dist/openui.spec.json", import.meta.url), "utf8")
  );
  assert.equal(spec.root, "Stack");
  assert.ok(spec.components.Stack);
  assert.ok(spec.components.ActionButton);
  assert.ok(spec.actions.CopyToClipboard);

  const parser = createParser(spec.schema);
  for (const src of [SAMPLE_OPENUI_TEST_REPORT, SAMPLE_OPENUI_FOLLOWUP]) {
    const result = parser.parse(src);
    assert.equal(result.root?.typeName, "Stack");
    assert.deepEqual(result.meta?.errors ?? [], []);
  }
});

test("generateSystemPrompt produces non-empty self-hosted prompt referencing @ToAssistant and @CopyToClipboard", () => {
  const spec = JSON.parse(
    fs.readFileSync(new URL("../dist/openui.spec.json", import.meta.url), "utf8")
  );
  const prompt = generateSystemPrompt({
    library: spec,
    promptOptions: agentFarmPromptOptions,
  });
  assert.ok(prompt.length > 1000);
  assert.ok(prompt.includes("@ToAssistant"));
  assert.ok(prompt.includes("@CopyToClipboard"));
});
