import type { CSSProperties, ReactNode } from "react";
import { W, wMono, tint, R, fs } from "../tokens";

export function Field({
  as: Wrapper = "label",
  label,
  hint,
  error,
  children,
}: {
  as?: "label" | "div";
  label: string;
  hint?: ReactNode;
  error?: ReactNode;
  children: ReactNode;
}) {
  return (
    <Wrapper style={{ display: "block" }}>
      <div
        style={{
          color: W.dim,
          fontSize: fs.meta,
          fontWeight: 500,
          marginBottom: 4,
        }}
      >
        {label}
      </div>
      {children}
      {error && (
        <div style={{ color: W.err, fontSize: fs.label, marginTop: 4, overflowWrap: "anywhere" }}>{error}</div>
      )}
      {hint && !error && (
        <div style={{ color: W.dim, fontSize: fs.label, marginTop: 4 }}>{hint}</div>
      )}
    </Wrapper>
  );
}

export function OptionToggle({
  label,
  badge,
  checked,
  onChange,
  warning,
  children,
}: {
  label: string;
  badge: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
  warning?: ReactNode;
  children: ReactNode;
}) {
  return (
    <label
      style={{
        display: "flex",
        alignItems: "flex-start",
        gap: 10,
        padding: "10px 12px",
        background: W.surface2,
        borderRadius: 4,
        border: `1px solid ${checked ? W.brand : W.border}`,
        cursor: "pointer",
      }}
    >
      <input
        type="checkbox"
        checked={checked}
        onChange={(e) => onChange(e.target.checked)}
        style={{ marginTop: 2 }}
        aria-label={label}
      />
      <div style={{ flex: 1, fontSize: fs.meta, color: W.text2 }}>
        <strong style={{ color: W.text }}>{label}</strong>
        <span
          style={{
            marginLeft: 8,
            fontSize: fs.micro,
            padding: "1px 6px",
            borderRadius: 2,
            background: `${tint(W.brand, 10)}`,
            color: W.brand,
            fontFamily: wMono,
          }}
        >
          {badge}
        </span>
        <div style={{ color: W.dim, fontSize: fs.label, marginTop: 3, lineHeight: 1.5 }}>
          {children}
        </div>
        {warning && (
          <div
            role="status"
            style={{
              marginTop: 8,
              padding: "6px 8px",
              background: `${tint(W.warn, 8)}`,
              border: `1px solid ${W.warn}`,
              borderRadius: 2,
              fontSize: fs.label,
              color: W.warn,
              lineHeight: 1.5,
            }}
          >
            {warning}
          </div>
        )}
      </div>
    </label>
  );
}

export function CliEquivalent({ children }: { children: ReactNode }) {
  return (
    <div
      style={{
        fontSize: fs.label,
        color: W.dim,
        marginTop: 4,
        padding: "8px 10px",
        background: W.surface2,
        borderRadius: 2,
        fontFamily: wMono,
        overflowWrap: "anywhere",
      }}
    >
      CLI equivalent:{" "}
      <span style={{ color: W.brand }}>{children}</span>
    </div>
  );
}

export const inputStyle: CSSProperties = {
  width: "100%",
  background: W.bg,
  color: W.text,
  border: `1px solid ${W.border}`,
  borderRadius: R.control,
  padding: "7px 10px",
  fontSize: fs.data,
  fontFamily: wMono,
  fontVariantNumeric: "tabular-nums",
  outline: "none",
};
