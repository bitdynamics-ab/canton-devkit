import { useEffect, useState } from "react";
import {
  BUILTIN_VALIDATORS,
  DEFAULT_VALIDATOR,
  fetchValidators,
  type ValidatorInfo,
  type ValidatorName,
} from "../api";

export interface ValidatorsState {
  validators: readonly ValidatorInfo[];
  names: readonly ValidatorName[];
  defaultValidator: ValidatorName;
  loaded: boolean;
}

const BUILTIN: ValidatorsState = {
  validators: [],
  names: BUILTIN_VALIDATORS,
  defaultValidator: DEFAULT_VALIDATOR,
  loaded: false,
};

const BUILTIN_AFTER_ERROR: ValidatorsState = { ...BUILTIN, loaded: true };

export function choose(
  state: Pick<ValidatorsState, "names" | "defaultValidator">,
  wanted: ValidatorName | null | undefined,
): ValidatorName {
  if (wanted && state.names.includes(wanted)) return wanted;
  if (state.names.length === 0 || state.names.includes(state.defaultValidator)) {
    return state.defaultValidator;
  }
  return state.names[0];
}

export function useValidators(instance: string | null | undefined): ValidatorsState {
  const [result, setResult] = useState<{ instance: string; value: ValidatorsState } | null>(null);

  useEffect(() => {
    if (!instance) return;
    let cancelled = false;
    fetchValidators(instance)
      .then((r) => {
        if (cancelled) return;
        const validators = r.validators ?? [];
        const value: ValidatorsState =
          validators.length === 0
            ? BUILTIN_AFTER_ERROR
            : {
                validators,
                names: validators.map((p) => p.name),
                defaultValidator: r.default_validator || validators[0].name,
                loaded: true,
              };
        setResult({ instance, value });
      })
      .catch(() => {
        if (!cancelled) setResult({ instance, value: BUILTIN_AFTER_ERROR });
      });
    return () => {
      cancelled = true;
    };
  }, [instance]);

  if (!instance || !result || result.instance !== instance) return BUILTIN;
  return result.value;
}
