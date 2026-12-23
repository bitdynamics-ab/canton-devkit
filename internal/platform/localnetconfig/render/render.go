package render

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"text/template"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/envkey"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
)

const (
	DirName           = "localnetconfig"
	ComposeFile       = "compose.localnet.yaml"
	CantonConf        = "canton/localnet.conf"
	CantonHealthCheck = "canton/health-check.sh"
	SpliceConf        = "splice/localnet.conf"
	SpliceHealthCheck = "splice/health-check.sh"
	NginxConf         = "nginx/devkit-validators.conf"
	ConsoleConf       = "console/app.conf"
	ConsoleScript     = "console/synchronizers.sc"
	ConsoleTokens     = "console/devkit-tokens.sh"
	AlphaEnv          = "alpha-protocol-version.env"
	ProfileSV         = "sv"
	ProfileSwaggerUI  = "swagger-ui"
	ProfileMultiSync  = "multi-sync"
	AlphaEnvVar       = "ALPHA_PROTOCOL_VERSION_ENV"
)

var owned = []string{
	ComposeFile, CantonConf, CantonHealthCheck, SpliceConf, SpliceHealthCheck,
	NginxConf, ConsoleConf, ConsoleScript, ConsoleTokens, AlphaEnv,
}

//go:embed templates/*.tmpl
var templateFS embed.FS

var templates = template.Must(template.New("render").Option("missingkey=error").Funcs(template.FuncMap{
	"q":     strconv.Quote,
	"subst": func(name string) string { return "${" + name + "}" },
	"ref":   func(name string) string { return "`" + name + "`" },
	"vhost": func(service, name, instance string) string {
		return service + "." + name + "." + instance + ".localhost"
	},
}).ParseFS(templateFS, "templates/*.tmpl"))

type Upstream struct {
	AlphaEnv  []byte
	Resources []byte
}

type File struct {
	Path string
	Data []byte
	Mode fs.FileMode
}

type Rendered struct {
	Files      []File
	OverlayEnv map[string]string
	Profiles   []string
}

func (r *Rendered) add(path string, data []byte, mode fs.FileMode) {
	r.Files = append(r.Files, File{Path: path, Data: data, Mode: mode})
}

func execute(name string, v view) []byte {
	var b bytes.Buffer
	if err := templates.ExecuteTemplate(&b, name, v); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func Render(plan *types.LocalNetConfigPlan, dir string, up Upstream) (*Rendered, error) {
	if plan.Instance == "" {
		return nil, errors.New("rendering a LocalNet config needs an instance name")
	}
	shape, err := ShapeFor(localnetconfig.SpliceMajor(plan.SpliceVersion))
	if err != nil {
		return nil, err
	}
	v := newView(plan, shape)
	out := &Rendered{OverlayEnv: map[string]string{}, Profiles: profiles(plan)}
	if plan.UpstreamEquivalent {
		return out, nil
	}
	for _, r := range plan.UpstreamRoles {
		if !r.On {
			out.OverlayEnv[envkey.Segment(r.Name)+"_PROFILE"] = "off"
		}
	}
	if len(v.Validators) > 0 || len(v.Generated) > 0 {
		out.add(CantonConf, execute("canton.conf.tmpl", v), 0o644)
	}
	if len(v.Validators) > 0 {
		out.add(CantonHealthCheck, execute("canton-health.sh.tmpl", v), 0o755)
		out.add(SpliceConf, execute("splice.conf.tmpl", v), 0o644)
		out.add(SpliceHealthCheck, execute("splice-health.sh.tmpl", v), 0o755)
		out.add(NginxConf, execute("nginx.conf.tmpl", v), 0o644)
	}
	console := len(v.Dedicated) > 0 && !v.upstreamMultiSync()
	if console {
		out.add(ConsoleConf, execute("console.conf.tmpl", v), 0o644)
		out.add(ConsoleScript, execute("synchronizers.sc.tmpl", v), 0o644)
		out.add(ConsoleTokens, execute("tokens.sh.tmpl", v), 0o755)
	}
	if up.AlphaEnv != nil {
		out.add(AlphaEnv, filterAlphaEnv(up.AlphaEnv, runningParticipants(plan)), 0o644)
		out.OverlayEnv[AlphaEnvVar] = filepath.Join(dir, AlphaEnv)
	}
	res, err := scaleResources(plan, up.Resources)
	if err != nil {
		return nil, err
	}
	if compose := composeOverlay(plan, v, dir, console, res); compose != nil {
		out.add(ComposeFile, compose, 0o644)
	}
	return out, nil
}

func profiles(p *types.LocalNetConfigPlan) []string {
	out := []string{ProfileSV}
	for _, r := range p.UpstreamRoles {
		if r.Name != localnetconfig.SVName && r.On {
			out = append(out, r.Name)
		}
	}
	out = append(out, ProfileSwaggerUI)
	if len(p.Synchronizers) > 1 {
		out = append(out, ProfileMultiSync)
	}
	return out
}

func runningParticipants(p *types.LocalNetConfigPlan) []string {
	var out []string
	for _, n := range p.Nodes {
		out = append(out, n.Name)
	}
	return out
}

type Input struct {
	Plan     *types.LocalNetConfigPlan
	DataDir  string
	Upstream Upstream
}

type Output struct {
	Dir         string
	ComposeFile string
	Files       []string
	OverlayEnv  map[string]string
	Profiles    []string
}

func Materialize(in Input) (*Output, error) {
	dir := filepath.Join(in.DataDir, DirName)
	r, err := Render(in.Plan, dir, in.Upstream)
	if err != nil {
		return nil, err
	}
	for _, rel := range owned {
		if err := os.Remove(filepath.Join(dir, rel)); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return nil, fmt.Errorf("remove stale %s: %w", rel, err)
		}
	}
	out := &Output{Dir: dir, OverlayEnv: r.OverlayEnv, Profiles: r.Profiles}
	for _, f := range r.Files {
		path := filepath.Join(dir, f.Path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create %s: %w", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, f.Data, f.Mode); err != nil {
			return nil, fmt.Errorf("write %s: %w", path, err)
		}
		if err := os.Chmod(path, f.Mode); err != nil {
			return nil, fmt.Errorf("chmod %s: %w", path, err)
		}
		out.Files = append(out.Files, path)
		if f.Path == ComposeFile {
			out.ComposeFile = path
		}
	}
	return out, nil
}
