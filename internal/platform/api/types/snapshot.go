package types

type Snapshot struct {
	SchemaVersion int    `json:"schema_version"`
	Instance      string `json:"instance"`
	SpliceVersion string `json:"splice_version"`
	CreatedAt     string `json:"created_at"`
	DevKitVersion string `json:"devkit_version"`

	Database *SnapshotDatabase `json:"database,omitempty"`
}

type SnapshotDatabase struct {
	Engine        string `json:"engine"`
	PostgresImage string `json:"postgres_image"`
	User          string `json:"user"`
	VolumeSuffix  string `json:"volume_suffix"`
	DatabaseCount int    `json:"database_count"`
	SizeBytes     int64  `json:"size_bytes"`
	ContentSHA    string `json:"content_sha"`
}
