import { useEffect, useReducer } from "react";
import {
  OPERATION_STEP_LABELS,
  type OperationProgressEvent,
  type ProgressOperation,
} from "../api";

export interface OperationProgress {
  label: string | null;
  failure: string | null;
  done: boolean;
  lost: boolean;
}

export const IDLE_OPERATION: OperationProgress = {
  label: null,
  failure: null,
  done: false,
  lost: false,
};

type Action =
  | { kind: "reset" }
  | { kind: "lost" }
  | { kind: "event"; operation: ProgressOperation; event: OperationProgressEvent };

export function applyOperationEvent(
  state: OperationProgress,
  operation: ProgressOperation,
  ev: OperationProgressEvent,
): OperationProgress {
  if (ev.operation !== operation) return state;
  switch (ev.kind) {
    case "step.started":
    case "step.progress":
      if (!ev.step) return state;
      return { ...state, label: OPERATION_STEP_LABELS[ev.step] ?? ev.step };
    case "step.failed":
      return { ...state, failure: ev.cause || ev.summary || "failed" };
    case "done":
      return { ...state, done: true };
    default:
      return state;
  }
}

export function isInFlight(state: OperationProgress): boolean {
  return state.label !== null && !state.done && state.failure === null && !state.lost;
}

function reducer(state: OperationProgress, action: Action): OperationProgress {
  switch (action.kind) {
    case "reset":
      return IDLE_OPERATION;
    case "lost":
      return { ...state, lost: true };
    case "event":
      return applyOperationEvent(state, action.operation, action.event);
  }
}

export function useOperationProgress(
  instance: string,
  operation: ProgressOperation,
  active: boolean,
): OperationProgress {
  const [state, dispatch] = useReducer(reducer, IDLE_OPERATION);

  useEffect(() => {
    if (!active || !instance) return;
    dispatch({ kind: "reset" });
    const es = new EventSource(`/api/instances/${encodeURIComponent(instance)}/events`);
    es.onmessage = (msg) => {
      let event: OperationProgressEvent;
      try {
        event = JSON.parse(msg.data) as OperationProgressEvent;
      } catch {
        return;
      }
      dispatch({ kind: "event", operation, event });
    };
    es.onerror = () => dispatch({ kind: "lost" });
    return () => es.close();
  }, [instance, operation, active]);

  return state;
}
