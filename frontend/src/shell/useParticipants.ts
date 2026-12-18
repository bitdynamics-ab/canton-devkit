import { useEffect, useState } from "react";
import {
  BUILTIN_PARTICIPANTS,
  DEFAULT_PARTICIPANT,
  fetchParticipants,
  type ParticipantInfo,
  type ParticipantName,
} from "../api";

export interface ParticipantsState {
  participants: readonly ParticipantInfo[];
  names: readonly ParticipantName[];
  defaultParticipant: ParticipantName;
  loaded: boolean;
}

const BUILTIN: ParticipantsState = {
  participants: [],
  names: BUILTIN_PARTICIPANTS,
  defaultParticipant: DEFAULT_PARTICIPANT,
  loaded: false,
};

const BUILTIN_AFTER_ERROR: ParticipantsState = { ...BUILTIN, loaded: true };

export function choose(
  state: Pick<ParticipantsState, "names" | "defaultParticipant">,
  wanted: ParticipantName | null | undefined,
): ParticipantName {
  if (wanted && state.names.includes(wanted)) return wanted;
  if (state.names.length === 0 || state.names.includes(state.defaultParticipant)) {
    return state.defaultParticipant;
  }
  return state.names[0];
}

export function useParticipants(instance: string | null | undefined): ParticipantsState {
  const [result, setResult] = useState<{ instance: string; value: ParticipantsState } | null>(null);

  useEffect(() => {
    if (!instance) return;
    let cancelled = false;
    fetchParticipants(instance)
      .then((r) => {
        if (cancelled) return;
        const participants = r.participants ?? [];
        const value: ParticipantsState =
          participants.length === 0
            ? BUILTIN_AFTER_ERROR
            : {
                participants,
                names: participants.map((p) => p.name),
                defaultParticipant: r.default_participant || participants[0].name,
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
