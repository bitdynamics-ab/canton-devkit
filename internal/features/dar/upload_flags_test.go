package dar

import "testing"

func TestUpload_AllValidatorsFlagAndItsHiddenAlias(t *testing.T) {
	for _, name := range []string{"all-validators", "all-participants"} {
		cmd := buildUpload()
		if err := cmd.ParseFlags([]string{"--" + name}); err != nil {
			t.Fatalf("--%s: %v", name, err)
		}
		if got, err := cmd.Flags().GetBool("all-validators"); err != nil || !got {
			t.Errorf("--%s: all-validators = %v, %v", name, got, err)
		}
	}
	if !buildUpload().Flags().Lookup("all-participants").Hidden {
		t.Error("--all-participants is visible")
	}
}
