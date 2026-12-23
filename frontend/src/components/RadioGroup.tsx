import { useId } from "react";
import { W, fs } from "../tokens";

export function RadioGroup<T extends string>({
  label,
  options,
  value,
  onChange,
}: {
  label: string;
  options: ReadonlyArray<readonly [T, string]>;
  value: T;
  onChange: (value: T) => void;
}) {
  const group = useId();
  return (
    <div role="radiogroup" aria-label={label} style={{ display: "flex", gap: 14, flexWrap: "wrap", fontSize: fs.meta }}>
      {options.map(([key, text]) => (
        <label key={key} style={{ display: "flex", gap: 6, alignItems: "center", color: key === value ? W.text : W.dim }}>
          <input type="radio" name={group} checked={key === value} onChange={() => onChange(key)} />
          {text}
        </label>
      ))}
    </div>
  );
}
