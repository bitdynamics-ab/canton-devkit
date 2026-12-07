package types

import "github.com/bitdynamics-ab/canton-devkit/internal/platform/skills"

type SkillsListResponse struct {
	SchemaVersion int            `json:"schema_version"`
	Skills        []skills.Skill `json:"skills"`
}

type SkillsInstallResponse struct {
	SchemaVersion int      `json:"schema_version"`
	Target        string   `json:"target"`
	Dir           string   `json:"dir"`
	Installed     []string `json:"installed"`
	Count         int      `json:"count"`
	Skipped       []string `json:"skipped"`
}
