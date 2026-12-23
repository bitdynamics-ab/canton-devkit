import type { CSSProperties, ReactNode } from "react";
import { W, wMono, R, fs, tint } from "../tokens";

export function Card({ title, hint, actions, children }: { title: string; hint?: ReactNode; actions?: ReactNode; children: ReactNode }) {
  return (
    <section style={cardStyle} aria-label={title}>
      <div style={{ display: "flex", alignItems: "baseline", flexWrap: "wrap", gap: "4px 10px", padding: "12px 14px 8px" }}>
        <span style={{ fontSize: fs.lead, fontWeight: 600, color: W.text }}>{title}</span>
        {hint && <span style={{ fontSize: fs.meta, color: W.dim }}>{hint}</span>}
        {actions && <span style={{ marginLeft: "auto", display: "inline-flex", alignItems: "center", gap: 8 }}>{actions}</span>}
      </div>
      <div style={{ overflowX: "auto" }}>{children}</div>
    </section>
  );
}

const cardStyle: CSSProperties = {
  background: W.surface,
  border: `1px solid ${W.border}`,
  borderRadius: R.card,
  overflow: "hidden",
};

export const tableStyle: CSSProperties = {
  width: "100%",
  borderCollapse: "collapse",
  fontSize: fs.data,
};

export const thStyle: CSSProperties = {
  textAlign: "left",
  fontSize: fs.label,
  fontWeight: 600,
  textTransform: "uppercase",
  letterSpacing: "0.04em",
  color: W.dim,
  padding: "6px 14px",
  background: W.sunken,
  borderBottom: `1px solid ${W.border}`,
  whiteSpace: "nowrap",
};

export const tdStyle: CSSProperties = {
  padding: "7px 14px",
  borderBottom: `1px solid ${tint(W.border, 60)}`,
  color: W.text2,
};

export const tdMono: CSSProperties = {
  ...tdStyle,
  fontFamily: wMono,
  fontVariantNumeric: "tabular-nums",
  color: W.text,
};

export const tdCenter: CSSProperties = {
  ...tdStyle,
  textAlign: "center",
};
