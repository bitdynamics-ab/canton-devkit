import { useState } from "react";
import type { ConfigDraft } from "./ConfigFields";

const keyOf = (name: string) => `cdk-config-draft:${name}`;

function stored(name: string): ConfigDraft | null {
  try {
    return JSON.parse(window.sessionStorage.getItem(keyOf(name)) ?? "null") as ConfigDraft | null;
  } catch {
    return null;
  }
}

function store(name: string, draft: ConfigDraft | null): void {
  try {
    if (draft) window.sessionStorage.setItem(keyOf(name), JSON.stringify(draft));
    else window.sessionStorage.removeItem(keyOf(name));
  } catch {
    return;
  }
}

export function useConfigDraft(name: string): [ConfigDraft | null, (draft: ConfigDraft | null) => void] {
  const [held, setHeld] = useState(() => ({ name, draft: stored(name) }));
  const current = held.name === name ? held : { name, draft: stored(name) };
  if (current !== held) setHeld(current);
  return [
    current.draft,
    (draft) => {
      store(name, draft);
      setHeld({ name, draft });
    },
  ];
}
