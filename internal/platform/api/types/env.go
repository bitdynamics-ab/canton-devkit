package types

type EnvExport struct {
	SchemaVersion int               `json:"schema_version"`
	Instance      string            `json:"instance"`
	Vars          map[string]string `json:"vars"`
}
