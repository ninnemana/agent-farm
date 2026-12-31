# Goldfish Annotated Review Report — Round 4

**Status:** resolved (7/7 auto-accepted & applied)
**Round:** 4 of 5 (Not clean — **0 Blockers**, 6 Majors, 1 Nit | *Rounds 1–3 resolved*)
**Target:** `DESIGN.md` (`L1-224`), `design-system/agent-farm/` (`MASTER.md` `L1-312`, `tokens.json` `L1-405`, `tokens.css` `L1-306`, `preview.html` `L1-628`, `preview.css` `L1-1479`, `preview.js` `L1-652`, `preview-light.png`, `preview-dark.png`)
**Reviewers (3 Fresh Isolated Goldfish Subagents):**
- `impeccable-design-director` (Assessment A — completed; Design Health: **33 / 40** [+6 from R3, +21 from R1], Cognitive Load: **8 / 8 PASS [0 failures]**, **0 Blockers**)
- `impeccable-detector-a11y` (Assessment B — completed; **`impeccable detect` 0 true positives**, **86 / 86 WCAG 2.1 AA pairs PASS**, **100% CSP PASS**, **0 Blockers**)
- `domain-structural-critic` (EGM Domain & Implementation Readiness — completed; Verdict: **CONDITIONAL GO** — **0 Blockers**, only **1 Major** [`R4C-1` Terrazzo config])

---

## Prioritized Findings & AI Suggestions

### [R4-01] [`domain-structural-critic`, `impeccable-detector-a11y`] - Severity: Major
*   **Affected Scope:** `MASTER.md:33`, `DESIGN.md:4-72` (`R4C-1`, `R4B-7`)
*   **Discrepancy Description:** `MASTER.md:33` specifies `exclude: ["primitive.*", "breakpoint.*"]` and legacy `modeSelectors` for `@terrazzo/plugin-css`. In Terrazzo v2, `*` matches only 1 segment (`primitive.color.neutral.0` is 4 deep and requires `**`), `typography.**` should also be excluded to match `tokens.css`, and v2 uses `permutations` (`input: { tzMode: "light" | "dark" }` + `prepare`) rather than `modeSelectors`. Also `DESIGN.md` frontmatter omits `chart-1..5` / `dark-chart-1..5`.
*   **Rationale:** Prevents Terrazzo v2 config errors and leaked primitive CSS variables on day one of `ui/packages/tokens` scaffolding.
*   **AI Suggestion:** `PROPOSE FIX`
*   **Proposed Edit:** Update `MASTER.md:33` to `exclude: ["primitive.**", "breakpoint.**", "typography.**"]` and Terrazzo v2 `permutations` (noting `base.css` owns `color-scheme`); add `chart-1..5` & `dark-chart-1..5` to `DESIGN.md` frontmatter.

### [R4-02] [`impeccable-detector-a11y`, `domain-structural-critic`] - Severity: Major
*   **Affected Scope:** `tokens.css:6, 119-155, 212-261` (`R4B-3`, `R4C-2`)
*   **Discrepancy Description:** `tokens.css:119-155` defines `--background: var(--af-background)`…`--chart-5: var(--af-chart-5)` only on `:root`, not on `.dark`. Placing `.dark` on a nested container (`<div class="dark">`) overrides `--af-*` while inheriting resolved Light hex values for `--background`…`--chart-5`.
*   **Rationale:** Breaks scoped `.dark` subtrees supported by `MASTER.md:133` (`&:where(.dark, .dark *)`).
*   **AI Suggestion:** `PROPOSE FIX`
*   **Proposed Edit:** Extract the shadcn alias block in `tokens.css` (and `shadcn-bridge.css`) under `:root, .dark` so scoped `.dark` subtrees re-evaluate all shadcn/Tailwind aliases against `.dark`'s `--af-*` tokens.

### [R4-03] [`impeccable-design-director`, `impeccable-detector-a11y`, `domain-structural-critic`] - Severity: Major
*   **Affected Scope:** `preview.html:70-79`, `preview.js:242-248, 274, 354-360`, `preview.css:377-383, 473-478, 1289-1293` (`R4A-1`, `R4B-2`, `R4C-3`)
*   **Discrepancy Description:** `#sidebarToggle` is dead when `.inspector-closed` is active, loses `aria-expanded` sync when the Inspector reopens, lacks `aria-controls`, and overflows `.nav-text` inside the `56px` track at `1024px–1279px`.
*   **Rationale:** Ensures `aria-expanded` always matches visual sidebar state across all breakpoints (WCAG 4.1.2).
*   **AI Suggestion:** `PROPOSE FIX`
*   **Proposed Edit:** Add `id="primarySidebar"` + `aria-controls="primarySidebar"`; drive sidebar expansion from a single explicit `.sidebar-expanded` class synced by `syncSidebarToggle()` inside `renderInspector()`, `closeInspector()`, and toggle click (allowing collapse even when Inspector is closed); lock/align `1024px–1279px` rail rules cleanly so `.nav-text` never overflows a `56px` track.

### [R4-04] [`impeccable-design-director`, `impeccable-detector-a11y`] - Severity: Major
*   **Affected Scope:** `preview.html:18-23, 253, 282, 310, 339`, `preview.js:191-221, 411-428, 591-615`, `preview.css:1029-1043, 1359-1375` (`R4A-2`, `R4B-1`, `R4B-5`, `R4B-8`)
*   **Discrepancy Description:** `#rowActionMenu` (`role="menu"`) offers phase-invalid actions (`Suspend` on `Suspended` `docs-search`, `Connect Client` on non-`Ready` rows), lacks `ArrowDown`/`ArrowUp`/`Home`/`End` and `Tab` dismissal, omits `aria-controls="rowActionMenu"` and sandbox-scoped `aria-label`, drops `triggerEl` on `Inspect Diagnostics`, lacks `Math.max(8, ...)` top clamp and scroll/resize close, and misses `44×44px` touch height on `.action-menu-item`.
*   **Rationale:** Completes WAI-ARIA 1.2 Menu Button compliance, error prevention (H5), and touch ergonomics.
*   **AI Suggestion:** `PROPOSE FIX`
*   **Proposed Edit:** Adapt menu items by `SANDBOXES[sandboxId].phase` (`Resume` on `suspended`, disable `Connect Client` unless `ready`, disable `Suspend` unless `ready`/`provisioning`); add arrow/`Home`/`End` keyboard nav, `Tab` dismiss, scroll/resize auto-close, `Math.max(8, ...)` clamp, `tabindex="-1"`, `aria-controls`, dynamic `aria-label`, and `trigger` capture for `Inspect Diagnostics`; add `.action-menu-item` to the `44px` touch-target rule.

### [R4-05] [`impeccable-design-director`, `impeccable-detector-a11y`, `domain-structural-critic`] - Severity: Major
*   **Affected Scope:** `preview.html:15-16`, `preview.js:94-95, 162-178, 539-546, 645-649` (`R4A-3`, `R4A-4`, `R4B-4`, `R4C-4`)
*   **Discrepancy Description:** (1) `#statusAnnouncer` (`aria-live="polite"`) and `#previewToast` (`role="status"`) fire duplicate screen-reader announcements on toasted events. (2) Clicking `#inspectorRemediation` on `k8s-upgrade` (`Show Provisioning Only`) announces `"Filtered to idle and terminating sandboxes"`. (3) Copy failure recovery guidance auto-dismisses after `2.6s` (contradicting `MASTER.md:269` "never auto-dismiss errors").
*   **Rationale:** Eliminates duplicate SR chatter, inaccurate remediation copy, and vanishing error recovery instructions.
*   **AI Suggestion:** `PROPOSE FIX`
*   **Proposed Edit:** Remove `role="status"` and add `aria-hidden="true"` on `#previewToast`; format remediation toast dynamically from `target`; support persistent dismissible error toasts (`{ persist: true, tone: 'error' }`) for clipboard failures.

### [R4-06] [`impeccable-detector-a11y`, `impeccable-design-director`] - Severity: Major
*   **Affected Scope:** `preview.css:1289-1305, 1384-1460`, `MASTER.md:86-88, 311` (`R4B-5`, `R4A-6`)
*   **Discrepancy Description:** At `768px`, the 6-column table remains tabular with `44px` row buttons, causing `~65px` horizontal scroll inside `.table-wrap`; at `1024px–1279px`, the overlay Inspector lacks the backdrop click-to-dismiss scrim documented in `MASTER.md:86`.
*   **Rationale:** Ensures genuine `0px` horizontal table overflow at `768px` and matches the documented overlay-drawer UX at `1024px–1279px`.
*   **AI Suggestion:** `PROPOSE FIX`
*   **Proposed Edit:** Activate the labeled stacked card layout at `@media (max-width: 860px)` (covering `768px` cleanly with `0px` table overflow) and add a click-to-dismiss backdrop scrim for `.console-frame:not(.inspector-closed)` at `1024px–1279px`.

### [R4-07] [`impeccable-design-director`, `impeccable-detector-a11y`] - Severity: Nit
*   **Affected Scope:** `preview.html:203-206, 551`, `preview.css:96-102, 594-604, 1058-1072, 1409-1413`, `preview.js:557-565`, `MASTER.md:100` (`R4A-5`, `R4A-7`, `R4B-6`, `R4B-8`)
*   **Discrepancy Description:** Generic `<div class="badge-strip" aria-label>` (needs `role="group"`); `.filter-pill-failed:hover` has no visual delta; token expiry at `0:00` doesn't call `announce(...)`; `.preview-toast` can clip `5px` at `375px`; mobile `#tableFilter` wrapper doesn't expand `100%`; `.topbar` uses `--af-surface` while `MASTER.md:100` says `--af-surface-chrome`.
*   **Rationale:** Quick high-craft polish items.
*   **AI Suggestion:** `PROPOSE FIX`
*   **Proposed Edit:** Apply all 6 minor fixes in the Round 4 batch.
