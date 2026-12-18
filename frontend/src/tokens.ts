// Design tokens. Each semantic color resolves through a CSS variable in
// index.css (:root dark, :root[data-theme="light"] light), so one W.*
// reference renders correctly in both themes.
export const W = {
  bg: "var(--bg-page)",
  surface: "var(--bg-surface)", // cards, sidebars, inputs
  surface2: "var(--bg-raised)", // menus, raised rows
  border: "var(--border-default)",
  borderHi: "var(--border-strong)", // hover borders
  text: "var(--text-primary)",
  text2: "var(--text-secondary)",
  dim: "var(--text-muted)",
  faint: "var(--text-faint)",
  brand: "var(--accent)", // buttons, tabs, active nav
  brandSoft: "var(--accent-subtle)", // active-nav fill, selection
  brandText: "var(--accent-text)",
  ok: "var(--ok-text)",
  warn: "var(--warn-text)",
  err: "var(--danger-text)",
  info: "var(--info-text)", // status/info + links
  mag: "#93A7F0", // series accent (data)
  rose: "#7BD2C6", // series accent (teal — data only)
  amber: "#C8971F", // series accent (deep amber — data)
  card: "var(--bg-surface)",
  rowHover: "var(--hover-tint)",
  selRow: "var(--active-tint)",

  sunken: "var(--bg-sunken)", // nav rail, card footers
  inset: "var(--bg-inset)", // wells, disabled fields
  onAccent: "var(--on-accent)", // text on accent-filled controls
  onAccentSolid: "var(--on-accent-solid)", // text on the solid CTA fill
  accentSolid: "var(--accent-solid)", // the primary-button fill (both themes)
  accentSolidHover: "var(--accent-solid-hover)",
  accentHover: "var(--accent-hover)",
  accentActive: "var(--accent-active)",
  teal: "#7BD2C6", // data accent — throughput, parties
  tealDeep: "#189E8C", // dense data accent — log sources
  okBg: "var(--ok-bg)",
  okBorder: "var(--ok-border)",
  okIcon: "var(--ok-text)",
  warnBg: "var(--warn-bg)",
  warnBorder: "var(--warn-border)",
  warnIcon: "var(--warn-text)",
  errBg: "var(--danger-bg)",
  errBorder: "var(--danger-border)",
  errIcon: "var(--danger-text)",
  infoBg: "var(--info-bg)",
  infoBorder: "var(--info-border)",
  focus: "var(--blue-500)", // 2px focus outline — identical in both themes
} as const;

// W.x is a CSS var, so `${W.x}1A` hex-alpha concat is invalid; color-mix
// over transparent is the equivalent.
export function tint(color: string, pct: number): string {
  return `color-mix(in srgb, ${color} ${pct}%, transparent)`;
}

export const wMono =
  "'JetBrains Mono', ui-monospace, 'SF Mono', Menlo, monospace";
export const wSans =
  "'Archivo', -apple-system, 'Segoe UI', 'Helvetica Neue', Arial, sans-serif";

export const R = { control: 2, card: 4, dialog: 8 } as const;

export const EASE = "cubic-bezier(0.2, 0.6, 0.2, 1)";
export const FAST = "120ms";

// Type scale — rem so the console honors the browser/OS font-size
// preference (accessibility), like the docs site. Sizes stay role-tuned:
// operational data is dense; prose (titles, descriptions, body copy) reads
// larger. Reference these instead of hardcoding px.
export const fs = {
  micro: "0.625rem", //   10px — tiny chart / badge micro-text
  label: "0.6875rem", // 11px — uppercase micro-labels, kbd, timestamps
  meta: "0.75rem", //     12px — dense secondary metadata
  data: "0.8125rem", //  13px — table cells, mono ids, nav, secondary text
  body: "0.875rem", //   14px — body prose, empty states, guidance
  lead: "0.9375rem", //  15px — screen descriptions, section headings
  strong: "1rem", //     16px — dialog titles, larger headings
  title: "1.375rem", //  22px — page titles
  stat: "1.625rem", //   26px — metric values
} as const;

export const wideCaps = {
  fontWeight: 600,
  fontStretch: "118%",
  letterSpacing: "0.08em",
  textTransform: "uppercase",
} as const;

// Quieter caps for data-table column headers.
export const tableCaps = {
  fontWeight: 500,
  letterSpacing: "0.05em",
  textTransform: "uppercase",
} as const;

const BUILTIN_PARTICIPANT_COLOR: Readonly<Record<string, string>> = {
  "app-user": W.brand,
  "app-provider": W.teal,
  sv: W.warn,
};

export const PARTICIPANT_PALETTE: readonly string[] = [W.mag, W.amber, W.tealDeep, W.info];

export function participantColor(name: string, order: readonly string[] = []): string {
  const pinned = BUILTIN_PARTICIPANT_COLOR[name];
  if (pinned) return pinned;
  const generated = order.filter((n) => !(n in BUILTIN_PARTICIPANT_COLOR));
  const index = Math.max(generated.indexOf(name), 0);
  return PARTICIPANT_PALETTE[index % PARTICIPANT_PALETTE.length];
}

// Shared by the Explorer Timeline + table so they never disagree.
export const TX_KIND_COLOR: Record<
  "transaction" | "reassignment" | "topology" | "checkpoint",
  string
> = {
  transaction: W.brand,
  reassignment: W.teal,
  topology: W.warn,
  checkpoint: W.dim,
};
