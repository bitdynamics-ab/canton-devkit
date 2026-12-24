package types

type Snapshot struct {
	SchemaVersion int    `json:"schema_version"`
	Instance      string `json:"instance"`
	SpliceVersion string `json:"splice_version"`
	CreatedAt     string `json:"created_at"`
	DevKitVersion string `json:"devkit_version"`

	Database *SnapshotDatabase `json:"database,omitempty"`

	Identity      string                 `json:"identity,omitempty"`
	Fingerprint   string                 `json:"fingerprint,omitempty"`
	Profiles      []string               `json:"profiles,omitempty"`
	Participants  []TopologyParticipant  `json:"participants,omitempty"`
	Synchronizers []SnapshotSynchronizer `json:"synchronizers,omitempty"`
	Packages      []SnapshotPackage      `json:"packages,omitempty"`
	ImageDigests  map[string]string      `json:"image_digests,omitempty"`
}

type SnapshotSynchronizer struct {
	Alias string `json:"alias"`
	ID    string `json:"id"`
}

type SnapshotPackage struct {
	Package       string `json:"package"`
	DAR           string `json:"dar"`
	MainPackageID string `json:"main_package_id"`
}

type SnapshotDatabase struct {
	Engine        string `json:"engine"`
	PostgresImage string `json:"postgres_image"`
	PgDataMount   string `json:"pg_data_mount,omitempty"`
	User          string `json:"user"`
	VolumeSuffix  string `json:"volume_suffix"`
	DatabaseCount int    `json:"database_count"`
	SizeBytes     int64  `json:"size_bytes"`
	ContentSHA    string `json:"content_sha"`
}
