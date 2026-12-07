package instancename

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

func ResolveName(cmd *cobra.Command, args []string) (string, error) {
	hasPos := len(args) > 0 && strings.TrimSpace(args[0]) != ""
	hasFlag := cmd.Flags().Changed("name")
	switch {
	case hasPos && hasFlag:
		return "", fmt.Errorf("provide the instance name as an argument OR --name, not both")
	case hasPos:
		return args[0], nil
	case hasFlag:
		name, _ := cmd.Flags().GetString("name")
		return name, nil
	default:
		return "", fmt.Errorf("instance name required: `localnet %s <name>` or `localnet %s --name <name>`", cmd.Name(), cmd.Name())
	}
}
