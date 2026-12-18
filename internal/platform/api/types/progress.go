package types

type Operation string

const (
	OperationUp       Operation = "up"
	OperationDown     Operation = "down"
	OperationRestart  Operation = "restart"
	OperationSnapshot Operation = "snapshot"
	OperationRestore  Operation = "restore"
	OperationCheck    Operation = "check"
	OperationApply    Operation = "apply"
)

type ProgressKind string

const (
	ProgressStepStarted  ProgressKind = "step.started"
	ProgressStepProgress ProgressKind = "step.progress"
	ProgressStepFinished ProgressKind = "step.finished"
	ProgressStepFailed   ProgressKind = "step.failed"
	ProgressWarn         ProgressKind = "warn"
	ProgressOutput       ProgressKind = "output"
	ProgressDone         ProgressKind = "done"
	ProgressCancelled    ProgressKind = "cancelled"
	ProgressResult       ProgressKind = "result"
)

type ProgressEvent struct {
	SchemaVersion int          `json:"schema_version"`
	Seq           uint64       `json:"seq"`
	Time          string       `json:"time"`
	Operation     Operation    `json:"operation"`
	Instance      string       `json:"instance"`
	Kind          ProgressKind `json:"kind"`
	Step          string       `json:"step,omitempty"`
	Detail        string       `json:"detail,omitempty"`
	Percent       int          `json:"percent,omitempty"`
	ElapsedMs     int64        `json:"elapsed_ms,omitempty"`
	Summary       string       `json:"summary,omitempty"`
	Cause         string       `json:"cause,omitempty"`
	ErrorCode     string       `json:"error_code,omitempty"`
	Message       string       `json:"message,omitempty"`
	Stream        string       `json:"stream,omitempty"`
	Text          string       `json:"text,omitempty"`
	Reason        string       `json:"reason,omitempty"`
	Result        any          `json:"result,omitempty"`
}
