---
name: Agent Farm
description: Dense operational console and Kubernetes Kennel operator design system (light and dark WCAG 2.1 AA themes).
colors:
  background: "#F8FAFC"
  surface: "#FFFFFF"
  surface-chrome: "#F4F6FA"
  surface-subtle: "#F1F5F9"
  row-selected: "#EFF6FF"
  foreground: "#0F172A"
  muted-foreground: "#475569"
  border: "#E2E8F0"
  border-strong: "#78869B"
  primary: "#2563EB"
  primary-hover: "#1D4ED8"
  on-primary: "#FFFFFF"
  link: "#2563EB"
  secondary: "#F1F5F9"
  on-secondary: "#0F172A"
  destructive: "#DC2626"
  destructive-hover: "#B91C1C"
  on-destructive: "#FFFFFF"
  ring: "#2563EB"
  status-ready: "#166534"
  status-ready-bg: "#DCFCE7"
  status-ready-border: "#86EFAC"
  status-provisioning: "#92400E"
  status-provisioning-bg: "#FEF3C7"
  status-provisioning-border: "#FCD34D"
  status-suspended: "#475569"
  status-suspended-bg: "#F1F5F9"
  status-suspended-border: "#CBD5E1"
  status-failed: "#B91C1C"
  status-failed-bg: "#FEE2E2"
  status-failed-border: "#FCA5A5"
  status-terminating: "#5B21B6"
  status-terminating-bg: "#EDE9FE"
  status-terminating-border: "#C4B5FD"
  chart-1: "#2563EB"
  chart-2: "#166534"
  chart-3: "#92400E"
  chart-4: "#5B21B6"
  chart-5: "#B91C1C"
  dark-background: "#090D16"
  dark-surface: "#111827"
  dark-surface-chrome: "#0D1320"
  dark-surface-subtle: "#1A2234"
  dark-row-selected: "#172540"
  dark-foreground: "#F8FAFC"
  dark-muted-foreground: "#94A3B8"
  dark-border: "#263144"
  dark-border-strong: "#64748B"
  dark-primary: "#2563EB"
  dark-primary-hover: "#1D4ED8"
  dark-on-primary: "#FFFFFF"
  dark-link: "#60A5FA"
  dark-secondary: "#1E293B"
  dark-on-secondary: "#F8FAFC"
  dark-destructive: "#DC2626"
  dark-destructive-hover: "#B91C1C"
  dark-on-destructive: "#FFFFFF"
  dark-ring: "#60A5FA"
  dark-status-ready: "#4ADE80"
  dark-status-ready-bg: "#052E16"
  dark-status-ready-border: "#166534"
  dark-status-provisioning: "#FBBF24"
  dark-status-provisioning-bg: "#422006"
  dark-status-provisioning-border: "#78350F"
  dark-status-suspended: "#94A3B8"
  dark-status-suspended-bg: "#1E293B"
  dark-status-suspended-border: "#334155"
  dark-status-failed: "#F87171"
  dark-status-failed-bg: "#450A0A"
  dark-status-failed-border: "#991B1B"
  dark-status-terminating: "#C4B5FD"
  dark-status-terminating-bg: "#2E1065"
  dark-status-terminating-border: "#6D28D9"
  dark-chart-1: "#60A5FA"
  dark-chart-2: "#4ADE80"
  dark-chart-3: "#FBBF24"
  dark-chart-4: "#C4B5FD"
  dark-chart-5: "#F87171"
typography:
  page-title:
    fontFamily: "\"IBM Plex Sans\", -apple-system, BlinkMacSystemFont, \"Segoe UI\", sans-serif"
    fontSize: "20px"
    fontWeight: 600
    lineHeight: "28px"
    letterSpacing: "-0.3px"
  section-heading:
    fontFamily: "\"IBM Plex Sans\", -apple-system, BlinkMacSystemFont, \"Segoe UI\", sans-serif"
    fontSize: "15px"
    fontWeight: 600
    lineHeight: "22px"
    letterSpacing: "-0.15px"
  body:
    fontFamily: "\"IBM Plex Sans\", -apple-system, BlinkMacSystemFont, \"Segoe UI\", sans-serif"
    fontSize: "14px"
    fontWeight: 400
    lineHeight: "20px"
  meta:
    fontFamily: "\"IBM Plex Sans\", -apple-system, BlinkMacSystemFont, \"Segoe UI\", sans-serif"
    fontSize: "12px"
    fontWeight: 500
    lineHeight: "16px"
  code:
    fontFamily: "\"JetBrains Mono\", ui-monospace, SFMono-Regular, Menlo, monospace"
    fontSize: "13px"
    fontWeight: 400
    lineHeight: "18px"
rounded:
  sm: "4px"
  md: "6px"
  lg: "8px"
  full: "9999px"
spacing:
  xs: "2px"
  sm: "4px"
  md: "8px"
  lg: "12px"
  xl: "16px"
  2xl: "24px"
  3xl: "32px"
components:
  button-primary:
    backgroundColor: "{colors.primary}"
    textColor: "{colors.on-primary}"
    rounded: "{rounded.md}"
    padding: "8px 12px"
  button-primary-hover:
    backgroundColor: "{colors.primary-hover}"
  button-destructive:
    backgroundColor: "{colors.destructive}"
    textColor: "{colors.on-destructive}"
    rounded: "{rounded.md}"
    padding: "8px 12px"
  card:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.foreground}"
    rounded: "{rounded.lg}"
    padding: "16px"
  status-badge:
    backgroundColor: "{colors.surface-subtle}"
    textColor: "{colors.foreground}"
    rounded: "{rounded.full}"
    padding: "4px 10px"
---

# DESIGN — Agent Farm

<!-- impeccable:design-map -->
Map: design-system/agent-farm/MASTER.md
Map: design-system/agent-farm/tokens.css
Map: design-system/agent-farm/tokens.json
Map: docs/ui-step2-handoff.md
Map: docs/ui-v1.5-admin-handoff.md
Map: docs/host-namespaces.md
Map: internal/controlplane/token.go
Map: internal/controller/sandbox_presets_test.go
Map: ANALYSIS.md
Full: .impeccable/design-full.md (Kennel operator architecture specification)

## Overview

Agent Farm pairs a Kubernetes operator (`kennel-operator`, full specification in `.impeccable/design-full.md`) with a dense, self-hosted operational web console (`ui/`, governed by `design-system/agent-farm/MASTER.md` — Option B: React 19 + TypeScript + Vite 8 + Tailwind CSS v4 + TanStack Query + self-hosted OpenUI Generative UI chat via `@openuidev/react-lang`, sharing Terrazzo W3C DTCG tokens and `openui.spec.json` with a future native SwiftUI iOS companion app).

- **Design dials:** Variance `4/10` (balanced/minimal), Motion `3/10` (subtle), Density `8/10` (dense Operate console).
- **Strict self-hosted CSP:** Bundle all JS, CSS, `lucide-react` SVGs, and WOFF2 fonts locally with zero CDN requests and zero static inline scripts or styles (runtime CSSOM positioning for Radix primitives is permitted under `style-src 'self'`).
- **Zero browser secret persistence:** Minted Scoped-Token v2 tokens stay strictly in memory; API key secrets are shown once in a copy-and-confirm modal.

## Colors

Token source of truth: `design-system/agent-farm/tokens.json` (compiled via Terrazzo to `tokens.css` and SwiftUI). Both light (`:root`) and dark (`@media (prefers-color-scheme: dark)` + `.dark`) themes are first-class and verified at WCAG 2.1 AA (`>= 4.5:1` text, `>= 3:1` interactive control borders and focus rings).

### Core Palette
- **Canvas & Surfaces:** Light `#F8FAFC` canvas (`--af-background`), `#FFFFFF` surface (`--af-surface`), `#F4F6FA` sidebar chrome (`--af-surface-chrome`), `#F1F5F9` subtle headers/hover (`--af-surface-subtle`), `#EFF6FF` selected row (`--af-row-selected`); Dark `#090D16`, `#111827`, `#0D1320`, `#1A2234`, `#172540`.
- **Ink & Borders:** Light `#0F172A` foreground, `#475569` muted foreground, `#E2E8F0` decorative 1px divider, `#78869B` interactive control border (`3.70:1`); Dark `#F8FAFC`, `#94A3B8`, `#263144`, `#64748B` (`3.73:1`).
- **Actions & Links:** Primary fill `#2563EB` (`#1D4ED8` hover, `5.17:1` / `6.70:1` with `#FFFFFF`) and Destructive fill `#DC2626` (`#B91C1C` hover, `4.83:1` / `6.47:1` with `#FFFFFF`) in both Light and Dark (fill-only in Dark); foreground accent link `--af-link` `#2563EB` Light / `#60A5FA` Dark; Focus ring `#2563EB` Light / `#60A5FA` Dark.

### Semantic Status (`Kennel.status.phase` + `Terminating`)
**The Never-Color-Alone Rule.** Always pair status color with a distinct `14px` SVG icon (`aria-hidden="true"`) and text label.
- **Ready:** Light `#166534` on `#DCFCE7` (`#86EFAC` border) / Dark `#4ADE80` on `#052E16` (`#166534` border).
- **Provisioning:** Light `#92400E` on `#FEF3C7` (`#FCD34D` border) / Dark `#FBBF24` on `#422006` (`#78350F` border).
- **Suspended:** Light `#475569` on `#F1F5F9` (`#CBD5E1` border) / Dark `#94A3B8` on `#1E293B` (`#334155` border).
- **Failed:** Light `#B91C1C` on `#FEE2E2` (`#FCA5A5` border) / Dark `#F87171` on `#450A0A` (`#991B1B` border).
- **Terminating:** Light `#5B21B6` on `#EDE9FE` (`#C4B5FD` border) / Dark `#C4B5FD` on `#2E1065` (`#6D28D9` border).

## Typography

Self-hosted WOFF2 fonts only on Web (`@fontsource-variable/ibm-plex-sans` + `@fontsource-variable/jetbrains-mono` with `font-display: swap`; native SF Pro + SF Mono with Dynamic Type on iOS):
- **Page Title:** IBM Plex Sans `600`, `20px` / `1.4`, `-0.3px` tracking.
- **Section Heading:** IBM Plex Sans `600`, `15px` / `1.467`, `-0.15px` tracking.
- **Body / Table Cell:** IBM Plex Sans `400`, `14px` / `1.429`.
- **Label / Meta:** IBM Plex Sans `500`, `12px` / `1.333`.
- **Code / Identifier:** JetBrains Mono `400`, `13px` / `1.385`.
- **Tabular numerals:** Apply `font-variant-numeric: tabular-nums` to quotas, counts, timestamps, TTL countdowns, and table metrics.

## Layout

- **Spacing grid:** Dense 4px rhythm (`2px`, `4px`, `8px`, `12px`, `16px`, `24px`, `32px`).
- **Desktop (`>= 1280px` 3-pane / `1024px–1279px` overlay inspector):** Collapsible left sidebar (`224px` expanded / `56px` rail when Inspector is open), `48px` sticky utility bar (`Cmd+K` search, theme toggle, Okta user menu), dense data table (`56px` 2-line rows), collapsible `360px` right diagnostics inspector (slide-over overlay at `1024px–1279px` so table columns keep `0px` horizontal overflow).
- **Tablet (`768px–1023px`):** `56px` icon rail + drawer, `>= 44×44px` touch targets.
- **Mobile (`< 768px`):** 4-tab bottom navigation (`Sandboxes`, `Chat` [`/chat`], `Keys`, `More`), stacked card rows replacing wide tables, `16px` minimum input font size, touch targets `>= 44×44px`.

## Elevation & Depth

Use crisp `1px solid var(--af-border)` structural borders and flat divider-separated inspector sections (zero nested cards, zero glassmorphism on data surfaces). Reserve shadows strictly for floating overlays:
- **Popover (`--af-shadow-popover`):** `0 4px 12px #0F172A14` (light) / `0 4px 16px #00000073` (dark).
- **Modal (`--af-shadow-modal`):** `0 12px 32px #0F172A29` (light) / `0 16px 40px #000000A6` (dark).

## Shapes

- **Controls & Inputs:** `6px` radius (`--af-radius-md`), uniform `32px` desktop height (`44px` mobile/coarse).
- **Panels, Cards, Drawers:** `8px` radius (`--af-radius-lg`).
- **Status Badges & Quota Pills:** `9999px` pill radius (`--af-radius-full`, `Capsule()` on iOS).
- **Motion:** `150ms` hover/focus/row highlight, `200ms` drawers/dialogs (`cubic-bezier(0.2, 0, 0, 1)`), full transition and keyframe suppression under `prefers-reduced-motion: reduce`.

## Components

- **Data Tables:** Semantic `<Table>` powered by `@tanstack/react-table` with native `<button aria-pressed>` selection inside `<th scope="row">` (no invalid `aria-selected` on plain `<tr>`), matching `56px` skeleton rows, and card fallback below `768px`.
- **Buttons:** Primary (`--af-primary`), Secondary (`--af-surface` + `--af-border-strong`), and Destructive (`--af-destructive` reserved for confirmation dialogs), visible `2px` `--af-ring` focus outline.
- **Dialogs & Inspector Drawers:** Radix `<Dialog>` for destructive confirmations (typing `<sandbox-id>` or `User.spec.email`) and one-time API key reveals; `<Sheet>` / collapsible `360px` panel for `Why` diagnostics with focus restoration on close.
- **Forms:** Never pre-disable primary submit buttons; validate on blur after entry or on submit with a focusable error summary and preserved input values.
- **Icons:** Self-hosted `lucide-react` SVGs (`14px` badges, `16px` inline, `18px` sidebar); never use raw Unicode glyphs as icons.

## Do's and Don'ts

### Do:
- **Do** verify both light (`:root`) and dark (`prefers-color-scheme: dark` + `.dark`) themes at `>= 4.5:1` text contrast and `>= 3:1` interactive control border contrast.
- **Do** pair every lifecycle phase badge with a distinct SVG icon, text label, and `aria-live="polite"` status announcements.
- **Do** keep all fonts, icons, scripts, and styles self-hosted under a strict `'self'` CSP.

### Don't:
- **Don't** persist minted tokens or API key secrets in `localStorage`, `sessionStorage`, or cookies.
- **Don't** use `--af-primary` or `--af-destructive` as foreground text on dark surfaces (use `--af-link` and `--af-status-failed`).
- **Don't** build data tables out of `div` grids, nest interactive controls inside `<tr tabindex="0">`, or pre-disable submit buttons.
