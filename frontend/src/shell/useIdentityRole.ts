import { useCallback, useState } from "react";
import type { Role } from "../api";

const VALIDATOR_NAME = /^[a-z][a-z0-9-]*$/;

function storageKey(instance: string): string {
  return `cdk-token-role:${instance}`;
}

function read(instance: string): Role | null {
  if (!instance) return null;
  try {
    const v = window.localStorage.getItem(storageKey(instance));
    if (v && VALIDATOR_NAME.test(v)) return v;
  } catch {
    // localStorage may be unavailable (private mode / sandbox).
  }
  return null;
}

export function useIdentityRole(instance: string): [Role | null, (r: Role) => void] {
  const [role, setRoleState] = useState<Role | null>(() => read(instance));
  const [seenInstance, setSeenInstance] = useState(instance);
  if (seenInstance !== instance) {
    setSeenInstance(instance);
    setRoleState(read(instance));
  }

  const setRole = useCallback(
    (r: Role) => {
      setRoleState(r);
      try {
        if (instance) window.localStorage.setItem(storageKey(instance), r);
      } catch {}
    },
    [instance],
  );

  return [role, setRole];
}
