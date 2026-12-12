---
name: Ledger 07A
colors:
  surface: '#fbf8ff'
  surface-dim: '#dad9e3'
  surface-bright: '#fbf8ff'
  surface-container-lowest: '#ffffff'
  surface-container-low: '#f4f2fd'
  surface-container: '#eeedf7'
  surface-container-high: '#e8e7f1'
  surface-container-highest: '#e3e1ec'
  on-surface: '#1a1b22'
  on-surface-variant: '#434652'
  inverse-surface: '#2f3038'
  inverse-on-surface: '#f1effa'
  outline: '#737784'
  outline-variant: '#c3c6d4'
  surface-tint: '#285aba'
  primary: '#104bab'
  on-primary: '#ffffff'
  primary-container: '#3564c5'
  on-primary-container: '#e2e8ff'
  inverse-primary: '#b1c5ff'
  secondary: '#006a65'
  on-secondary: '#ffffff'
  secondary-container: '#87f1e9'
  on-secondary-container: '#006f69'
  tertiary: '#6d4a00'
  on-tertiary: '#ffffff'
  tertiary-container: '#8c6000'
  on-tertiary-container: '#ffe5c2'
  error: '#ba1a1a'
  on-error: '#ffffff'
  error-container: '#ffdad6'
  on-error-container: '#93000a'
  primary-fixed: '#dae2ff'
  primary-fixed-dim: '#b1c5ff'
  on-primary-fixed: '#001946'
  on-primary-fixed-variant: '#00419e'
  secondary-fixed: '#8af4ec'
  secondary-fixed-dim: '#6cd8d0'
  on-secondary-fixed: '#00201e'
  on-secondary-fixed-variant: '#00504c'
  tertiary-fixed: '#ffdeae'
  tertiary-fixed-dim: '#fabc52'
  on-tertiary-fixed: '#281900'
  on-tertiary-fixed-variant: '#604100'
  background: '#fbf8ff'
  on-background: '#1a1b22'
  surface-variant: '#e3e1ec'
typography:
  headline-lg:
    fontFamily: Inter
    fontSize: 28px
    fontWeight: '600'
    lineHeight: 36px
    letterSpacing: -0.02em
  headline-md:
    fontFamily: Inter
    fontSize: 20px
    fontWeight: '600'
    lineHeight: 28px
    letterSpacing: -0.015em
  headline-sm:
    fontFamily: Inter
    fontSize: 16px
    fontWeight: '600'
    lineHeight: 24px
    letterSpacing: -0.01em
  body-lg:
    fontFamily: Inter
    fontSize: 15px
    fontWeight: '400'
    lineHeight: 22px
  body-md:
    fontFamily: Inter
    fontSize: 14px
    fontWeight: '400'
    lineHeight: 20px
  body-sm:
    fontFamily: Inter
    fontSize: 13px
    fontWeight: '400'
    lineHeight: 18px
  label-lg:
    fontFamily: Inter
    fontSize: 13px
    fontWeight: '500'
    lineHeight: 18px
  label-md:
    fontFamily: Inter
    fontSize: 12px
    fontWeight: '500'
    lineHeight: 16px
  label-sm:
    fontFamily: Inter
    fontSize: 11px
    fontWeight: '500'
    lineHeight: 14px
    letterSpacing: 0.02em
rounded:
  sm: 0.125rem
  DEFAULT: 0.25rem
  md: 0.375rem
  lg: 0.5rem
  xl: 0.75rem
  full: 9999px
spacing:
  gutter: 1rem
  margin: 1.5rem
  space-xs: 0.25rem
  space-sm: 0.5rem
  space-md: 1rem
  space-lg: 1.5rem
  space-xl: 2rem
---

## Brand & Style

This design system is built for a desktop-first financial ledger and portfolio accounting application. The target audience consists of analytical users, personal wealth managers, and finance-literate individuals who require high information density, immediate numerical scannability, and zero visual distraction.

The UI evokes calm, clinical precision and institutional trustworthiness. It adopts a **Corporate / Modern** minimalism approach—stripping away decorative chrome, brand logos, icons, and sidebars in favor of a pure, content-first ledger workspace. Hierarchy is established through crisp 1px structural borders, high-contrast typography, and disciplined whitespace rather than gradients or heavy shadows.

## Colors

The palette is anchored in a high-clarity light mode designed for extended desktop reading:

- **Canvas & Surfaces:** The application background uses a cool, neutral light gray (`#F8F8F8`) to reduce glare, while all data cards, tables, and the top navigation bar sit on pure white (`#FFFFFF`) surfaces.
- **Borders:** Structural separation is handled by a 1px hairline border (`#E4E4E7`).
- **Typography:** Primary text and financial amounts use deep charcoal (`#171717`) for maximum contrast. Secondary labels, timestamps, and metadata use muted zinc (`#71717A`).
- **Interactive & Primary Accent:** Cobalt blue (`#3564C5`) is reserved for primary actions, active navigation states, selected controls, and the primary line chart series.
- **Semantic Status:** Positive returns, profits, and normal states use forest green (`#15803D`). Losses, negative variances, and missing-price alerts use crimson red (`#DC2626`).
- **Chart Series:** Multi-dimensional charts follow a strict five-color sequence: Cobalt Blue (`#3564C5`), Teal (`#219B94`), Amber Gold (`#E6AA42`), Muted Violet (`#9074C8`), and Neutral Gray (`#A1A1AA`).

## Typography

The system pairs `Inter` for Latin characters and numerals with system-native CJK sans-serif fallbacks (`PingFang SC` on macOS, `Microsoft YaHei` on Windows) to ensure crisp rendering across bilingual financial ledgers.

- **Tabular Numerals:** All monetary values, percentages, dates, and table columns must enforce `font-variant-numeric: tabular-nums` so digits align vertically across rows for instant scanning and comparison.
- **Hierarchy:** Large KPI totals use `headline-lg` (28px, SemiBold) with tight tracking. Card titles use `headline-sm` (16px, SemiBold). Dense ledger tables use `body-sm` (13px) for cell values and `label-md` (12px) for column headers.

## Layout & Spacing

The layout uses a **Fixed Grid** tailored for desktop viewports, centered within a maximum container width of `1280px` with `24px` (`1.5rem`) outer margins.

- **Grid Structure:** A 12-column grid with `16px` (`1rem`) gutters organizes summary KPI cards, analytical charts, and full-width ledger tables.
- **Navigation Architecture:** There is no sidebar. A full-width, pure white (`#FFFFFF`) horizontal top navigation bar sits above the `#F8F8F8` canvas, separated by a `1px` `#E4E4E7` bottom border.
- **Responsive Adaptation:** On desktop (`>= 1024px`), multi-column KPI rows and side-by-side chart/table splits are active. Below `1024px`, grid columns collapse to single-column stacked cards while preserving `16px` internal card padding (`space-md`).

## Elevation & Depth

This design system relies on **Low-Contrast Outlines** rather than drop shadows or surface blurs.

- **Surface Separation:** Depth is achieved strictly through contrast between the `#F8F8F8` page background and `#FFFFFF` card containers, reinforced by a crisp `1px solid #E4E4E7` border.
- **No Heavy Shadows:** Cards, tables, and the top navigation bar sit flat on the canvas. Only transient overlays (such as date-picker popovers or dropdown menus) may use a subtle, tight ambient shadow (`0 4px 12px rgba(23, 23, 23, 0.06)`) paired with a `1px solid #E4E4E7` border.

## Shapes

The shape language is **Soft** (`roundedness: 1`), using a restrained `0.25rem` (`4px`) base radius for buttons, inputs, and badges, and `0.5rem` (`8px`) for primary data cards and modal containers. This slight softening keeps the interface approachable while maintaining the sharp, structured geometry expected of a financial ledger.

## Components

- **Top Navigation Bar:** Pure white (`#FFFFFF`) background with a `1px solid #E4E4E7` bottom border. Contains **only** horizontal text links—no brand name, no logo, and no icons. Active links are styled in `#3564C5` with a `2px` bottom indicator bar; inactive links use `#71717A` and transition to `#171717` on hover.
- **Cards:** `#FFFFFF` background, `1px solid #E4E4E7` border, `8px` border radius, and `16px`–`24px` (`space-md` to `space-lg`) internal padding.
- **Buttons:**
  - *Primary:* Solid `#3564C5` fill, `#FFFFFF` text, `4px` radius, `36px` height.
  - *Secondary / Outline:* `#FFFFFF` fill, `1px solid #E4E4E7` border, `#171717` text, `#F8F8F8` hover state.
- **Ledger Tables:** Pure white rows separated by `1px solid #E4E4E7` horizontal dividers. Column headers use `label-md` in `#71717A`. Numeric columns are right-aligned with `tabular-nums`. Profit/normal values render in `#15803D`; loss/missing-price values render in `#DC2626`.
- **Inputs & Selectors:** `#FFFFFF` fill, `1px solid #E4E4E7` border, `4px` radius. Focus states apply a `1px solid #3564C5` border.
- **Checkboxes & Radio Buttons:** `1px solid #E4E4E7` border in unselected state; solid `#3564C5` fill with white indicator when selected.
- **Chips & Status Badges:** Compact `4px` radius pills. Normal/profit badges use subtle green tint with `#15803D` text; missing-price/loss badges use subtle red tint with `#DC2626` text.
