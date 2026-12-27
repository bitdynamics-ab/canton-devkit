package telemetry

import (
	"slices"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/spf13/cobra"
)

func RecordCommand(cmd *cobra.Command, ok bool) {
	name, tokenAction := localnetCommand(cmd)
	if name == "" {
		return
	}
	outcome := "ok"
	if !ok {
		outcome = "fail"
	}
	inc("dpm/command", name)
	inc("dpm/command_exit", name+"/"+outcome)
	inc("dpm/token_action", tokenAction)
	recordContext()
	recordInstallOnce()
}

func localnetCommand(cmd *cobra.Command) (name, tokenAction string) {
	var names []string
	for c := cmd; c != nil && c.HasParent(); c = c.Parent() {
		names = append(names, c.Name())
	}
	slices.Reverse(names)
	if len(names) < 2 || names[0] != "localnet" {
		return "", ""
	}
	if names[1] == "token" && len(names) > 2 {
		tokenAction = names[2]
	}
	return names[1], tokenAction
}

type ScreenName string

func RecordScreen(name ScreenName) {
	incOnce("dpm/ui_feature", string(name))
}

func RecordDocker(engine, composeVersion string) {
	inc("dpm/docker_engine", normEngine(engine))
	inc("dpm/compose_version_bucket", composeBucket(composeVersion))
}

func RecordDoctorFailure(name types.CheckName) {
	inc("dpm/doctor_fail", slug(string(name)))
}
