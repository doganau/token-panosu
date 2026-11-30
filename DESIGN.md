# Design System — Token Panosu

## Aesthetic Direction
Token Panosu blends **calm data journalism** with a **tactile isometric studio**. Numbers, quota bars, and time-series charts stay quiet, scannable, and high-contrast, while the live office stage adds warmth without obscuring data or workspace geometry.

## Typography & Hierarchy
- **Primary Sans:** `Figtree` (`system-ui` fallback), `font-variant-numeric: tabular-nums` on every figure, percentage, dollar amount, and timestamp.
- **Monospace:** `ui-monospace, "SF Mono", Menlo, Consolas, monospace` for CLI commands, local paths, hashes, and model identifiers.
- **Clean Entry:** Headings (`h1`, `h2`) stand on their own without decorative eyebrow pill clusters above them.

## Color, Contrast & Tonal Surfaces
- **Surfaces:** Soft warm paper (`#f6f7f9` ground, `#ffffff` surface) in light mode; deep slate (`#0b0e13` ground, `#121720` surface) in dark mode. The isometric `.office-stage` preserves its rich dark architectural lighting in both themes (`color-scheme: only dark`).
- **WCAG AA Semantic Tokens:**
  - **Claude Accent (Light / Dark):** `#a8551e` (≥4.85:1 on white/paper) / `#ea8b52`
  - **Warning Text (Light / Dark):** `#945704` (≥5.4:1 on white/paper) / `#f5b84b`
  - **Solid Destructive Button (`.btn-solid-danger`):** `#c83228` background with `#ffffff` text in both themes (≥5.14:1 contrast).
  - **ChatGPT (Codex):** Concrete emerald (`#0b7a5e` light / `#2dd4a8` dark)
  - **Gemini & Antigravity:** Midnight sapphire (`#1d4ed8` light / `#60a5fa` dark), with secondary 3P (`Claude & GPT`) pool bars in calm emerald/violet (`var(--ok)` / `#8b5cf6`).
- **Scoped Demo Palette:** Landing-page demo office tabs set `data-saglayici` strictly on `#demo-sahne-kapsam` rather than `:root`, preventing provider accent bleed into surrounding landing sections.

## Office-Scoped Data Truthfulness & Interaction Standards
- **Strict Per-Office Device Scoping:** Every computer's `izinli_saglayici` (`c`, `g`, `m`, `cg`, `cm`, `gm`, `cgm`) governs which offices render that computer on isometric desks/monitors, KPI counters, quota rows, and per-computer tables. Separate-account computers (`farkli_hesap_<ofis>`) never dilute shared `100 / n` office quota shares.
- **No Side-Stripe Borders or Card-in-Card Clutter:** Cards use uniform `1px` full-perimeter borders (`color-mix(in oklab, ...)` when semantic emphasis is needed) — never `border-left` / `border-top` stripes. Lists, quota shares, toggles, and settings rows inside `.card` use clean hairline dividers (`border-bottom: 1px solid var(--line)`).
- **Native Modal Confirmations & Responsive Tables:** All destructive actions open a native `<dialog>` (`showModal()`, `overscroll-behavior: contain`, `html:has(dialog[open]) { overflow: hidden }`, mobile-safe width `min(440px, calc(100vw - 24px))`). Multi-column tables convert cleanly to labeled mobile stacks via `.yigin-tablo` below `640px`, and coarse-pointer inputs/selects/textareas enforce `font-size: 16px` and `min-height: 44px` to prevent iOS forced zoom.
- **Layout Containment & Non-Occluding Simulation Stage:**
  - Data-heavy `.card` sections below the fold use `content-visibility: auto` (with `contain: layout style paint` fallback) so 60 FPS isometric animations never trigger global page reflows.
  - **Desk Pills (`.desk-label`):** Compact single-line pills (`● Ad · $Tutar`) anchored above monitors so multi-row cards never cover screens.
  - **Character-Attached Micro Speech Bubbles (`.ofis-balon`):** Compact translucent micro-pills (`10px` type, `max-width: 132px`, `4.5px` pointer tail) anchored above each speaker's head while gently repelling from desk pills.
