package dar

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

const (
	name         = "e2e-dar"
	basePath     = "/api/instances/" + name + "/dar"
	readyTimeout = 5 * time.Minute
	settle       = time.Minute
)

var participants = []string{"app-provider", "app-user", "sv"}

type participant struct {
	ledger harness.Ledger
	party  string
}

type journey struct {
	*harness.Harness
	web          *harness.Web
	participants map[string]participant
}

type darRow struct {
	Main    string `json:"main"`
	Name    string `json:"name"`
	Version string `json:"version"`
}

type vetting struct {
	Participant string `json:"participant"`
	Vetted      bool   `json:"vetted"`
	Error       string `json:"error"`
}

func TestDAR(t *testing.T) {
	h := harness.New(t, "dar")
	j := &journey{Harness: h, participants: map[string]participant{}}
	project := newProject(h)

	j.Step("a LocalNet is up", j.up)

	var v1, v2 archive
	j.Step("build-upload builds and uploads to one participant", func() {
		call := j.cli("build-upload", "--project", project.dir, "--participant", "app-provider")
		v1 = project.archive("1.0.0")
		if !strings.Contains(call.Stdout, v1.id) {
			j.Fatalf("output does not name package %s\n%s", v1.id, call.Stdout)
		}
		j.requireUsable(v1, "app-provider")
		j.requirePackage(v1, false, "app-user", "sv")
		call.Verified("the package is usable on the chosen participant only")
	})

	j.Step("both surfaces list the DAR", func() {
		var viaCLI []darRow
		cli := j.cli("list", "--participant", "app-provider", "--format", "json")
		cli.Decode(j.Harness, &viaCLI)
		var viaWeb struct {
			Dars []darRow `json:"dars"`
		}
		web := j.web.Get(basePath + "?participant=app-provider")
		web.Decode(j.Harness, &viaWeb)
		want := darRow{Main: v1.id, Name: packageName, Version: "1.0.0"}
		if !slices.Contains(viaCLI, want) || !slices.Contains(viaWeb.Dars, want) || len(viaCLI) != len(viaWeb.Dars) {
			j.Fatalf("want %+v in both lists\nCLI: %+v\nWeb: %+v", want, viaCLI, viaWeb.Dars)
		}
		cli.Verified("lists the uploaded DAR, same as the Web UI")
		web.Verified("lists the uploaded DAR, same as the CLI")
	})

	j.Step("the Web UI uploads to every participant", func() {
		project.setSource(mainV2)
		project.setVersion("2.0.0")
		j.DPM(project.dir, "build")
		v2 = project.archive("2.0.0")
		call := j.webUpload(v2, participants...)
		j.requireUsable(v2, participants...)
		call.Verified("the package is usable on every chosen participant")
	})

	j.Step("vetting can be turned off and on", func() {
		j.requireVetting(v2, map[string]bool{"app-provider": true, "app-user": true, "sv": true})
		path := basePath + "/" + v2.id + "/vetting/app-provider"
		off := j.web.Post(path, map[string]bool{"vetted": false})
		j.requireUnusable(v2, "app-provider")
		j.requireUsable(v2, "app-user")
		j.requireVetting(v2, map[string]bool{"app-provider": false, "app-user": true, "sv": true})
		on := j.web.Post(path, map[string]bool{"vetted": true})
		j.requireUsable(v2, "app-provider")
		off.Join(on.Call).Verified("the package stops and resumes working on that participant")
	})

	j.Step("remove unvets, then deletes with --purge", func() {
		unvet := j.cli("remove", v2.id, "--participant", "app-user")
		j.requireUnusable(v2, "app-user")
		j.requirePackage(v2, true, "app-user")
		unvet.Verified("the package stops working but stays on the participant")
		dars := func() []darRow {
			var rows []darRow
			j.cli("list", "--participant", "sv", "--format", "json").Decode(j.Harness, &rows)
			return rows
		}
		removed := func(row darRow) bool { return row.Main == v2.id }
		v3 := j.unusedArchive(project)
		j.cli("upload", v3.path, "--participant", "sv")
		if !slices.ContainsFunc(dars(), func(row darRow) bool { return row.Main == v3.id }) {
			j.Fatal("the DAR to purge was not uploaded")
		}
		purge := j.cli("remove", v3.id, "--participant", "sv", "--purge")
		if slices.ContainsFunc(dars(), func(row darRow) bool { return row.Main == v3.id }) {
			j.Fatal("the purged DAR is still listed")
		}
		if !slices.ContainsFunc(dars(), removed) {
			j.Fatal("purging one DAR removed another")
		}
		purge.Verified("--purge deletes the DAR and no other")
	})

	j.Step("upload --all-participants", func() {
		call := j.cli("upload", v1.path, "--all-participants", "--synchronize")
		j.requireUsable(v1, participants...)
		call.Verified("the package is usable on every participant")
	})

	j.Step("download returns the uploaded file", func() {
		copied := filepath.Join(j.TempDir(), "copy.dar")
		call := j.cli("download", v1.id, "--participant", "app-provider", "--out", copied)
		want, err := os.ReadFile(v1.path)
		j.Must(err)
		got, err := os.ReadFile(copied)
		j.Must(err)
		if !bytes.Equal(got, want) {
			j.Fatalf("downloaded %d bytes differ from the %d uploaded", len(got), len(want))
		}
		call.Verified("returns the uploaded bytes")
	})

	j.Step("info and inspect show what is inside", func() {
		file := j.CLI("localnet", "dar", "info", v2.path, "--deep")
		for _, want := range []string{v2.id, "template Note", "choice Retag"} {
			if !strings.Contains(file.Stdout, want) {
				j.Fatalf("dar info lacks %q\n%s", want, file.Stdout)
			}
		}
		file.Verified("shows a DAR file's package, templates and choices")
		uploaded := j.cli("info", v2.id, "--participant", "app-provider")
		if !strings.Contains(uploaded.Stdout, packageName) || !strings.Contains(uploaded.Stdout, "- Main") {
			j.Fatalf("dar info of an uploaded package:\n%s", uploaded.Stdout)
		}
		uploaded.Verified("shows an uploaded package's modules")
		inspect := j.web.Get(basePath + "/" + v2.id + "/inspect?participant=app-provider")
		for _, want := range []string{v2.id, `"Note"`, `"Retag"`} {
			if !strings.Contains(string(inspect.Body), want) {
				j.Fatalf("inspect lacks %s", want)
			}
		}
		inspect.Verified("shows the uploaded package's templates and choices")
	})

	j.Step("both surfaces diff two versions", func() {
		var files struct {
			SameName bool   `json:"main_name_matches"`
			Version  string `json:"main_version_delta"`
		}
		cli := j.CLI("localnet", "dar", "diff", v1.path, v2.path, "--format", "json")
		cli.Decode(j.Harness, &files)
		if !files.SameName || files.Version != "bumped" {
			j.Fatalf("dar diff: %+v", files)
		}
		cli.Verified("recognizes a newer version of the same package")
		var uploaded struct {
			Changed []struct {
				Name  string   `json:"name"`
				Added []string `json:"choices_added"`
			} `json:"templates_changed"`
		}
		web := j.web.Get(basePath + "/diff?participant=app-provider&a=" + v1.id + "&b=" + v2.id)
		web.Decode(j.Harness, &uploaded)
		if len(uploaded.Changed) != 1 || uploaded.Changed[0].Name != "Note" || !slices.Equal(uploaded.Changed[0].Added, []string{"Retag"}) {
			j.Fatalf("web diff: %s", web.Body)
		}
		web.Verified("shows exactly the choice that was added")
	})

	j.Step("watch uploads on save and tells the Web UI", func() { j.watch(project) })
}

func (j *journey) up() {
	var versions struct {
		Versions []harness.CatalogueVersion `json:"versions"`
	}
	j.CLI("localnet", "versions", "--offline", "--format", "json").Decode(j.Harness, &versions)
	j.SelectVersion(versions.Versions)
	localnet := j.Project("canton-" + name)
	j.Cleanup(func() {
		if j.Failed() {
			localnet.SaveLogs()
		}
		j.TryCLI("localnet", "remove", name, "--force")
	})
	j.CLI("localnet", "up", name, "--version", j.Version)
	localnet.RequireHealthy(readyTimeout)
	j.web = j.StartWeb()

	var env struct {
		Vars map[string]string `json:"vars"`
	}
	j.CLI("localnet", "env", name, "--format", "json").Decode(j.Harness, &env)
	for _, p := range participants {
		prefix := "CANTON_" + strings.ToUpper(strings.ReplaceAll(p, "-", "_"))
		ledger := harness.Ledger{URL: env.Vars[prefix+"_JSON_LEDGER_API_URL"], Token: env.Vars[prefix+"_JWT"]}
		party, err := ledger.NewParty("e2e-notes")
		j.Must(err)
		j.participants[p] = participant{ledger: ledger, party: party}
	}
}

func (j *journey) cli(verb string, args ...string) *harness.Result {
	j.Helper()
	return j.CLI(append([]string{"localnet", "dar", verb, "--instance", name}, args...)...)
}

func (j *journey) use(dar archive, at string) error {
	p := j.participants[at]
	return p.ledger.Create(p.party, dar.id+":Main:Note", map[string]any{"owner": p.party, "text": "hello"})
}

func (j *journey) requireUsable(dar archive, at ...string) {
	j.Helper()
	for _, p := range at {
		j.Eventually(settle, "a contract can be created on "+p, func() error { return j.use(dar, p) })
	}
}

func (j *journey) requireUnusable(dar archive, at string) {
	j.Helper()
	j.Eventually(settle, "contracts are refused on "+at, func() error {
		if j.use(dar, at) == nil {
			return fmt.Errorf("a contract was created from package %s", dar.id)
		}
		return nil
	})
	j.Must(j.participants[at].ledger.Authenticate())
}

func (j *journey) requirePackage(dar archive, want bool, at ...string) {
	j.Helper()
	for _, p := range at {
		got, err := j.participants[p].ledger.HasPackage(dar.id)
		j.Must(err)
		if got != want {
			j.Fatalf("package %s on %s: present=%t, want %t", dar.id, p, got, want)
		}
	}
}

func (j *journey) requireVetting(dar archive, want map[string]bool) {
	j.Helper()
	check := func(surface string, rows []vetting) error {
		got := map[string]bool{}
		for _, row := range rows {
			if row.Error != "" {
				return fmt.Errorf("%s: %+v", surface, row)
			}
			got[row.Participant] = row.Vetted
		}
		if !maps.Equal(got, want) {
			return fmt.Errorf("%s reports %v, want %v", surface, got, want)
		}
		return nil
	}
	j.Eventually(settle, "both surfaces report the vetting", func() error {
		web := j.web.Get(basePath + "/" + dar.id + "/vetting")
		var viaWeb struct {
			Participants []vetting `json:"participants"`
		}
		web.Decode(j.Harness, &viaWeb)
		if err := check("web", viaWeb.Participants); err != nil {
			return err
		}
		cli := j.cli("list", "--vetting", "--format", "json")
		var rows []struct {
			ID           string    `json:"main_package_id"`
			Participants []vetting `json:"participants"`
		}
		cli.Decode(j.Harness, &rows)
		for _, row := range rows {
			if row.ID == dar.id {
				if err := check("cli", row.Participants); err != nil {
					return err
				}
				web.Verified("matches where the package works")
				cli.Verified("--vetting matches where the package works")
				return nil
			}
		}
		return fmt.Errorf("dar list --vetting lacks %s", dar.id)
	})
}

func (j *journey) webUpload(dar archive, at ...string) *harness.Response {
	j.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, p := range at {
		j.Must(form.WriteField("participants", p))
	}
	part, err := form.CreateFormFile("file", filepath.Base(dar.path))
	j.Must(err)
	file, err := os.Open(dar.path)
	j.Must(err)
	defer func() { _ = file.Close() }()
	_, err = io.Copy(part, file)
	j.Must(err)
	j.Must(form.Close())
	r := j.web.Do(http.MethodPost, basePath, form.FormDataContentType(), &body)
	var response struct {
		Results []struct {
			Participant string   `json:"participant"`
			OK          bool     `json:"ok"`
			IDs         []string `json:"dar_ids"`
			Error       string   `json:"error"`
		} `json:"results"`
	}
	if r.Status != http.StatusOK {
		j.Fatalf("upload: HTTP %d\n%s", r.Status, r.Body)
	}
	r.Decode(j.Harness, &response)
	if len(response.Results) != len(at) {
		j.Fatalf("upload results: %+v", response.Results)
	}
	for _, result := range response.Results {
		if !result.OK || !slices.Contains(result.IDs, dar.id) {
			j.Fatalf("upload to %s: %+v", result.Participant, result)
		}
	}
	return r
}

func (j *journey) unusedArchive(p project) archive {
	j.Helper()
	p.setVersion("3.0.0")
	j.DPM(p.dir, "build")
	return p.archive("3.0.0")
}

func (j *journey) watch(p project) {
	events := j.web.Subscribe("/api/dar/watch/events?instance=" + name)
	p.setVersion("4.0.0")
	watch := j.StartCLI("watch.log", "localnet", "dar", "watch", "--instance", name,
		"--participant", "app-provider", "--project", p.dir, "--publish-to", j.web.URL())
	uploaded := func(dar archive) {
		j.Helper()
		j.requireUsable(dar, "app-provider")
		j.waitEvent(events, "upload_finished", dar.id)
	}
	built := func(version string) archive {
		j.Helper()
		j.Eventually(settle, "watch builds "+version, func() error {
			_, err := mainPackageID(filepath.Join(p.dir, ".daml", "dist", packageName+"-"+version+".dar"), version)
			if err != nil {
				return fmt.Errorf("%w\n%s", err, watch.Output())
			}
			return nil
		})
		return p.archive(version)
	}
	uploaded(built("4.0.0"))
	p.setVersion("5.0.0")
	uploaded(built("5.0.0"))
	if out := watch.Output(); strings.Contains(out, "watch publish:") {
		j.Fatalf("watch could not reach the Web UI\n%s", out)
	}
	events.Verified("receives each upload with its package id")
	if code := watch.Interrupt(); code != 0 || !strings.Contains(watch.Output(), "watch exiting.") {
		j.Fatalf("watch did not exit cleanly on interrupt: exit %d\n%s", code, watch.Output())
	}
	j.waitEvent(events, "watch_stopped", "")
	watch.Verified("uploads on start and on every save, and stops on interrupt")
}

func (j *journey) waitEvent(events *harness.Stream, kind, id string) {
	j.Helper()
	j.Eventually(settle, "the Web UI hears "+kind, func() error {
		for _, raw := range events.Events() {
			var event struct {
				Kind string `json:"event"`
				ID   string `json:"dar_id"`
			}
			if err := json.Unmarshal([]byte(raw), &event); err != nil {
				return err
			}
			if event.Kind == kind && event.ID == id {
				return nil
			}
		}
		return fmt.Errorf("events so far: %v", events.Events())
	})
}
