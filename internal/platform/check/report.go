package check

import (
	"bytes"
	"fmt"
	"io"
	"os"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func WriteReport(out io.Writer, format, junitFile string, report types.CheckReport, o Output) error {
	if path := os.Getenv("GITHUB_STEP_SUMMARY"); format == FormatGitHub && path != "" {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return fmt.Errorf("open the job summary: %w", err)
		}
		defer func() { _ = f.Close() }()
		o.Summary = f
	}
	if err := Write(out, format, report, o); err != nil {
		return err
	}
	if junitFile == "" {
		return nil
	}
	var b bytes.Buffer
	if err := WriteJUnit(&b, report, o); err != nil {
		return err
	}
	if err := os.WriteFile(junitFile, b.Bytes(), 0o644); err != nil {
		return fmt.Errorf("write --junit-file: %w", err)
	}
	return nil
}
