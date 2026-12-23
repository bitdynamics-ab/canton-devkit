import { useRef, useState, type ReactNode } from "react";
import { W, tint, R, FAST } from "../tokens";

export function FileDropZone({
  label,
  accept,
  busy = false,
  onFile,
  children,
}: {
  label: string;
  accept: string;
  busy?: boolean;
  onFile: (file: File) => void;
  children: ReactNode;
}) {
  const [dragOver, setDragOver] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);

  function choose() {
    if (!busy) inputRef.current?.click();
  }

  function take(file: File | undefined) {
    if (file && !busy) onFile(file);
  }

  return (
    <>
      <div
        onDragOver={(e) => {
          e.preventDefault();
          setDragOver(!busy);
        }}
        onDragLeave={() => setDragOver(false)}
        onDrop={(e) => {
          e.preventDefault();
          setDragOver(false);
          take(e.dataTransfer.files?.[0]);
        }}
        onClick={choose}
        onKeyDown={(e) => {
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            choose();
          }
        }}
        role={busy ? undefined : "button"}
        tabIndex={busy ? -1 : 0}
        aria-label={busy ? undefined : label}
        style={{
          border: `1px dashed ${dragOver ? W.brand : W.borderHi}`,
          background: dragOver ? tint(W.brand, 6) : W.sunken,
          borderRadius: R.control,
          padding: "18px 16px",
          cursor: busy ? "default" : "pointer",
          textAlign: "center",
          transition: `background-color ${FAST}, border-color ${FAST}`,
        }}
      >
        {children}
      </div>
      <input
        ref={inputRef}
        type="file"
        accept={accept}
        style={{ display: "none" }}
        onChange={(e) => {
          const file = e.target.files?.[0];
          e.target.value = "";
          take(file);
        }}
      />
    </>
  );
}
