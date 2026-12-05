package types

type SpliceVersion struct {
	Tag            string `json:"tag"`
	Status         string `json:"status"`
	Channel        string `json:"channel,omitempty"`
	Major          string `json:"major"`
	Commit         string `json:"commit"`
	UpstreamCommit string `json:"upstream_commit,omitempty"`
	ImageRepo      string `json:"image_repo,omitempty"`
	V2Capable      bool   `json:"v2_capable"`
	MultiSync      bool   `json:"multi_sync"`
	Note           string `json:"note,omitempty"`
}

type SpliceVersionsResponse struct {
	SchemaVersion   int             `json:"schema_version"`
	LatestAlias     string          `json:"latest_alias"`
	Versions        []SpliceVersion `json:"versions"`
	UpstreamFetched bool            `json:"upstream_fetched"`
	UpstreamWarning string          `json:"upstream_warning,omitempty"`
}
