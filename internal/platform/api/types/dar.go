package types

type DARRow struct {
	Main        string `json:"main"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	Vetted      *bool  `json:"vetted,omitempty"`
}

type DARListResponse struct {
	SchemaVersion int      `json:"schema_version"`
	Instance      string   `json:"instance"`
	Role          string   `json:"role"`
	Participant   string   `json:"participant"`
	Dars          []DARRow `json:"dars"`
}

type DARVettingRow struct {
	Role        string `json:"role"`
	Participant string `json:"participant"`
	Vetted      bool   `json:"vetted"`
	Error       string `json:"error,omitempty"`
}

type DARVettingResponse struct {
	SchemaVersion int             `json:"schema_version"`
	Instance      string          `json:"instance"`
	Main          string          `json:"main"`
	Participants  []DARVettingRow `json:"participants"`
}

type DARVettingToggleResponse struct {
	SchemaVersion int    `json:"schema_version"`
	Instance      string `json:"instance"`
	Main          string `json:"main"`
	Role          string `json:"role"`
	Participant   string `json:"participant"`
	Vetted        bool   `json:"vetted"`
}

type DARUploadRoleResult struct {
	Role        string   `json:"role"`
	Participant string   `json:"participant"`
	OK          bool     `json:"ok"`
	DarIDs      []string `json:"dar_ids,omitempty"`
	Count       int      `json:"count"`
	Error       string   `json:"error,omitempty"`
}

type DARUploadResponse struct {
	SchemaVersion int                   `json:"schema_version"`
	Instance      string                `json:"instance"`
	Results       []DARUploadRoleResult `json:"results"`
	TotalUploaded int                   `json:"total_uploaded"`
}
