import { defineConfig } from "@terrazzo/cli";
import css from "@terrazzo/plugin-css";

export default defineConfig({
  tokens: ["../../../design-system/agent-farm/tokens.json"],
  outDir: "./dist/",
  plugins: [
    css({
      filename: "tokens.css",
      exclude: ["primitive.**", "breakpoint.**", "typography.**"],
      variableName(token) {
        const cleaned = token.id
          .replace(/^semantic\.color\./, "")
          .replace(/^layout\./, "")
          .replace(/^zIndex\./, "z-")
          .replace(/\./g, "-");
        return `--af-${cleaned}`;
      },
      permutations: [
        {
          input: { tzMode: "light" },
          prepare(contents) {
            return `:root {\n${contents}\n}`;
          },
        },
        {
          input: { tzMode: "dark" },
          prepare(contents) {
            return `@media (prefers-color-scheme: dark) {\n  :root:not(.light) {\n${contents}\n  }\n}\n\n.dark {\n${contents}\n}`;
          },
        },
      ],
    }),
  ],
});
