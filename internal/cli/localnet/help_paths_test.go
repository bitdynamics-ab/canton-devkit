package localnet

import (
	"regexp"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func TestHelpNamesNoSourcePath(t *testing.T) {
	sourcePath := regexp.MustCompile(`\binternal/|\.go\b`)
	var check func(cmd *cobra.Command)
	check = func(cmd *cobra.Command) {
		texts := []string{cmd.Short, cmd.Long, cmd.Example}
		cmd.Flags().VisitAll(func(f *pflag.Flag) { texts = append(texts, f.Usage) })
		for _, text := range texts {
			if found := sourcePath.FindString(text); found != "" {
				t.Errorf("%s help names a source path (%q): %s", cmd.CommandPath(), found, text)
			}
		}
		for _, child := range cmd.Commands() {
			check(child)
		}
	}
	check(Build(false))
}
