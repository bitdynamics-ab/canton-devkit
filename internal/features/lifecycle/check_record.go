package lifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

type recordProblem struct {
	message string
	detail  string
	steps   []string
}

const (
	busyTries = 5
	busyPause = 25 * time.Millisecond
)

func instanceBusy(name string) bool {
	if jobs.Active(name) {
		return true
	}
	for range busyTries {
		if !registry.Held(name) {
			return false
		}
		time.Sleep(busyPause)
	}
	return true
}

type refusal struct {
	progress.NopProgress
	cause error
}

func (r *refusal) FailStep(_ progress.Step, _ string, cause error) { r.cause = cause }

func refusedByUp(in *localnetconfig.Input, s *registry.State) error {
	prog := &refusal{}
	run, _ := loadConfig(prog, &UpOptions{Name: s.Name, Config: in, IgnoreRemote: true}, s)
	if _, _, err := localnetconfig.PlanOf(s); run == nil || err != nil {
		return prog.cause
	}
	run.planFor(prog, s.Name, s)
	return prog.cause
}

func (c *instanceCheck) command(verb string) string {
	return "canton-devkit localnet " + verb + " " + c.name
}

func (c *instanceCheck) logsCommand(service string) string {
	return c.command("logs") + " --service " + service
}

func (c *instanceCheck) refreshCommand() string {
	return "canton-devkit localnet refresh --name " + c.name
}

func (c *instanceCheck) waitCommand() string {
	return c.command("check") + " --wait 10m"
}

func (c *instanceCheck) repair(ctx context.Context, steps ...string) []string {
	if c.busy() {
		return []string{c.waitCommand()}
	}
	if p := c.problem(ctx); p != nil {
		return p.steps
	}
	return steps
}

func (c *instanceCheck) live(ctx context.Context) bool {
	health, err := c.containers(ctx)
	return err != nil || slices.ContainsFunc(health, func(h ContainerHealth) bool {
		return h.State == "running" || h.State == "restarting" || h.State == "paused"
	})
}

func (c *instanceCheck) up(ctx context.Context) []string {
	switch {
	case c.planErr != nil:
		return c.replace(ctx)
	case c.inputErr == nil:
		return []string{c.command("up")}
	}
	if source := c.source(); source != "" {
		return []string{c.upWithFile(source, source)}
	}
	return []string{c.command("up") + " --file <file>"}
}

func (c *instanceCheck) bringUp(ctx context.Context) []string {
	steps := c.up(ctx)
	if c.planErr == nil && c.live(ctx) {
		steps = append([]string{c.command("down")}, steps...)
	}
	return steps
}

func (c *instanceCheck) goesWithTheInstance(path string) bool {
	return strings.HasPrefix(path+string(filepath.Separator), c.state.DataDir+string(filepath.Separator))
}

func (c *instanceCheck) source() string {
	source := strings.TrimPrefix(c.state.Topology.Source, localnetconfig.BuiltinSource)
	if c.goesWithTheInstance(source) {
		return ""
	}
	in, err := localnetconfig.ReadInput(source)
	if err != nil || refusedByUp(in, c.state) != nil {
		return ""
	}
	return source
}

func (c *instanceCheck) copyOfInput() string {
	file, other := c.name+"."+localnetconfig.InputFile, c.name+".saved."+localnetconfig.InputFile
	if dirs := c.state.Topology.Dirs; len(dirs) > 0 && !c.goesWithTheInstance(dirs[0]) {
		if info, err := os.Stat(dirs[0]); err == nil && info.IsDir() {
			file, other = filepath.Join(dirs[0], file), filepath.Join(dirs[0], other)
		}
	}
	if _, err := os.Lstat(file); err == nil {
		return other
	}
	return file
}

func (c *instanceCheck) replace(ctx context.Context) []string {
	saved := filepath.Join(c.state.DataDir, localnetconfig.DirName, localnetconfig.InputFile)
	file := c.source()
	var steps []string
	content := file
	switch {
	case file == "" && c.inputErr == nil:
		file, content = c.copyOfInput(), saved
		steps = append(steps, "cp "+shellPath(saved)+" "+shellPath(file))
	case file == "":
		file = "<file>"
	}
	if c.state.Status == registry.StatusRunning || c.live(ctx) {
		steps = append(steps, c.command("down"))
	}
	return append(steps, c.command("remove"), c.createWithFile(file, content, c.state.SpliceVersion))
}

func (c *instanceCheck) upWithFile(file, content string) string {
	up := c.command("up") + " --file " + shellPath(file)
	if f := configAt(content); f != nil && f.Remote != nil {
		up += " --ignore-remote"
	}
	return up
}

func (c *instanceCheck) createWithFile(file, content, version string) string {
	if file == "<file>" {
		return c.command("up") + " --file <file>"
	}
	up := c.upWithFile(file, content)
	if f := configAt(content); f != nil && f.SpliceVersion != "" {
		return up + uncurated(f.SpliceVersion)
	}
	return up + versionFlags(version)
}

func configAt(file string) *localnetconfig.File {
	in, err := localnetconfig.ReadInput(file)
	if err != nil {
		return nil
	}
	f, _ := localnetconfig.Parse(in.YAML)
	return f
}

func versionFlags(version string) string {
	if version == "" {
		return ""
	}
	return " --version " + version + uncurated(version)
}

func uncurated(version string) string {
	if _, err := splice.Resolve(version); err != nil {
		return " --allow-uncurated"
	}
	return ""
}

func shellPath(path string) string { return shellArgument(runtime.GOOS, path) }

func (c *instanceCheck) problem(ctx context.Context) *recordProblem {
	s := c.state
	switch {
	case c.readErr != nil:
		return c.unreadable()
	case s.Status != registry.StatusRunning && c.busy():
		return &recordProblem{
			message: fmt.Sprintf("another operation on the instance is not finished (status %s)", s.Status),
			steps:   []string{c.waitCommand()},
		}
	case s.Status == registry.StatusPaused:
		return c.paused(ctx)
	case localnetconfig.Unapplied(s):
		return c.withContainers(ctx, notUpWithConfig(s.Name), c.up(ctx)...)
	case s.Status == registry.StatusRunning || c.observed(ctx) == registry.StatusRunning:
		return nil
	case s.Status == registry.StatusStopped:
		return c.stopped(ctx)
	}
	return c.withContainers(ctx, fmt.Sprintf("the instance is %s", s.Status), c.startAgain(ctx)...)
}

func (c *instanceCheck) observed(ctx context.Context) registry.Status {
	s := c.state
	health, err := c.containers(ctx)
	if err != nil || s.Status == registry.StatusCreating || s.Status == registry.StatusStopping {
		return s.Status
	}
	return liveStatus(s, health)
}

func (c *instanceCheck) withContainers(ctx context.Context, message string, steps ...string) *recordProblem {
	p := &recordProblem{message: message, steps: steps}
	if health, err := c.containers(ctx); err == nil {
		if bad := unhealthyContainers(health); len(bad) > 0 {
			p.detail = describeContainers(bad)
			p.steps = append([]string{c.logsCommand(bad[0].Service)}, steps...)
		}
	}
	return p
}

func (c *instanceCheck) unreadable() *recordProblem {
	p := &recordProblem{message: "the instance record cannot be read", detail: c.readErr.Error()}
	if errors.Is(c.readErr, registry.ErrNewerSchema) {
		p.steps = []string{"upgrade canton-devkit to the release that wrote the record, or a later one"}
		return p
	}
	var version string
	if idx, err := registry.ReadIndex(); err == nil {
		for _, e := range idx.Entries {
			if e.Name == c.name {
				version = e.SpliceVersion
			}
		}
	}
	up := c.command("up") + versionFlags(version)
	saved := filepath.Join(registry.DataDirFor(c.name), localnetconfig.DirName, localnetconfig.InputFile)
	if _, err := os.Stat(saved); err == nil {
		up = c.createWithFile(saved, saved, version)
		p.detail += "\nPass the original LocalNet config instead of the saved copy when it names files with relative paths."
	} else {
		p.detail += "\nThe record also held the profiles of the instance; pass them to up again with --profile."
	}
	path := registry.PathFor(c.name)
	p.steps = []string{"mv " + shellPath(path) + " " + shellPath(path+".broken"), up}
	return p
}

func (c *instanceCheck) paused(ctx context.Context) *recordProblem {
	health, err := c.containers(ctx)
	switch {
	case err != nil || slices.ContainsFunc(health, func(h ContainerHealth) bool { return h.State == "paused" }):
		return &recordProblem{message: "the instance is paused", steps: []string{c.command("resume")}}
	case len(health) == 0:
		return &recordProblem{message: "the record says that the instance is paused, but it has no containers", steps: c.bringUp(ctx)}
	}
	return c.withContainers(ctx, "the record says that the instance is paused, but none of its containers is", c.command("restart"))
}

func (c *instanceCheck) stopped(ctx context.Context) *recordProblem {
	p := &recordProblem{message: "the instance is stopped", steps: []string{c.command("start")}}
	if health, err := c.containers(ctx); err == nil && len(health) == 0 && (c.planErr != nil || c.inputErr != nil) {
		p.steps = c.bringUp(ctx)
	}
	return p
}

func (c *instanceCheck) startAgain(ctx context.Context) []string {
	if health, err := c.containers(ctx); c.planErr != nil && err == nil && len(health) > 0 {
		return []string{c.command("restart")}
	}
	return c.up(ctx)
}

func (c *instanceCheck) record(ctx context.Context) check.Outcome {
	if p := c.problem(ctx); p != nil {
		return check.Fail("%s", p.message).WithDetail(p.detail).WithRemediation(p.steps...)
	}
	s := c.state
	if s.Status != registry.StatusRunning {
		return check.Warn("the record says %s, but the containers run", s.Status).WithRemediation(c.refreshCommand())
	}
	if changed := changedGeneratedFiles(s); len(changed) > 0 {
		return check.Warn("%d generated file%s changed since up", len(changed), pluralS(len(changed))).
			WithDetail(strings.Join(changed, "\n")).
			WithRemediation(c.repair(ctx, c.bringUp(ctx)...)...)
	}
	return check.Pass("running, schema %d", s.SchemaVersion)
}

func (c *instanceCheck) config(ctx context.Context) check.Outcome {
	switch {
	case c.planErr != nil:
		return check.Fail("the saved plan of the LocalNet config cannot be used, so up refuses this instance").
			WithDetail(c.planErr.Error()).
			WithRemediation(c.unlessBusy(c.replace(ctx)...)...)
	case c.inputErr != nil:
		return check.Fail("the saved copy of the LocalNet config cannot be used, so up needs the file").
			WithDetail(c.inputErr.Error()).
			WithRemediation(c.unlessBusy(c.bringUp(ctx)...)...)
	case localnetconfig.Unapplied(c.state):
		return check.Skip("no up has finished with the config yet")
	}
	return check.Pass("the config and its plan are saved")
}

func (c *instanceCheck) unlessBusy(steps ...string) []string {
	if c.busy() {
		return []string{c.waitCommand()}
	}
	return steps
}

func changedGeneratedFiles(s *registry.State) []string {
	var out []string
	for _, f := range s.GeneratedFiles {
		data, err := os.ReadFile(filepath.Join(s.DataDir, filepath.FromSlash(f.Path)))
		if err != nil {
			out = append(out, f.Path+": missing")
			continue
		}
		sum := sha256.Sum256(data)
		if "sha256:"+hex.EncodeToString(sum[:]) != f.SHA256 {
			out = append(out, f.Path+": edited")
		}
	}
	return out
}
