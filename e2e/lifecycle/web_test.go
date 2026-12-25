package lifecycle

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

const reconcileWindow = 20 * time.Second

type webDriver struct {
	h   *harness.Harness
	web *harness.Web
}

const (
	instancesPath = "/api/instances"
	instancePath  = instancesPath + "/" + name
)

func (d webDriver) get(path string, into any) *harness.Call {
	d.h.Helper()
	r := d.web.Get(path)
	r.Decode(d.h, into)
	return r.Call
}

func (d webDriver) act(action string) *harness.Call {
	d.h.Helper()
	return d.web.Post(instancePath+"/"+action, struct{}{}).Call
}

func (d webDriver) bringUp(path string, body any) *harness.Call {
	d.h.Helper()
	r := d.web.Post(path, body)
	if r.Status != http.StatusAccepted {
		d.h.Fatalf("POST %s: HTTP %d, want 202", path, r.Status)
	}
	return r.Join(d.web.WaitDone(instancePath + "/events"))
}

func (d webDriver) refused(r *harness.Response, reason string) *harness.Call {
	d.h.Helper()
	if r.Status/100 != 4 || !strings.Contains(string(r.Body), reason) {
		d.h.Fatalf("want a 4xx refusal mentioning %q, got HTTP %d\n%s", reason, r.Status, r.Body)
	}
	return r.Call
}

func (d webDriver) Versions() ([]harness.CatalogueVersion, *harness.Call) {
	var v versionList
	c := d.get("/api/splice/versions", &v)
	return v.Versions, c
}

func (d webDriver) Doctor() (doctorReport, *harness.Call) {
	var r doctorReport
	c := d.get("/api/doctor?version="+d.h.Version, &r)
	return r, c
}

func (d webDriver) UpRefused(instance, version string) *harness.Call {
	body := fmt.Sprintf(`{"name":%q,"version":%q}`, instance, version)
	return d.refused(d.web.Do(http.MethodPost, instancesPath, "application/json", strings.NewReader(body)), version)
}

func (d webDriver) Up(version string) *harness.Call {
	return d.bringUp(instancesPath, map[string]string{"name": name, "version": version})
}

func (d webDriver) UpAgain() *harness.Call { return d.bringUp(instancePath+"/up", struct{}{}) }

func (d webDriver) Status() (instance, *harness.Call) {
	var i instance
	c := d.get(instancePath, &i)
	return i, c
}

func (d webDriver) List() (instanceList, *harness.Call) {
	var l instanceList
	c := d.get(instancesPath, &l)
	return l, c
}

func (d webDriver) Env() (map[string]string, *harness.Call) {
	var e envExport
	c := d.get(instancePath+"/app-config?format=json", &e)
	return e.Vars, c
}

func (d webDriver) Token(role string) (string, *harness.Call) {
	var token struct {
		Token string `json:"token"`
	}
	r := d.web.Post(instancePath+"/jwt", map[string]string{"role": role})
	r.Decode(d.h, &token)
	return token.Token, r.Call
}

func (d webDriver) Containers() (containerList, *harness.Call) {
	var l containerList
	c := d.get(instancePath+"/containers", &l)
	return l, c
}

func (d webDriver) ContainerLogs(container harness.Container) (string, *harness.Call) {
	r := d.web.Get(instancePath + "/containers/" + container.Name + "/logs")
	return string(r.Body), r.Call
}

func (d webDriver) RestartContainer(container harness.Container) *harness.Call {
	return d.act("containers/" + container.Name + "/restart")
}

func (d webDriver) Reconcile() *harness.Call {
	time.Sleep(reconcileWindow)
	return &harness.Call{}
}

func (d webDriver) Pause() *harness.Call  { return d.act("pause") }
func (d webDriver) Resume() *harness.Call { return d.act("resume") }
func (d webDriver) Stop() *harness.Call   { return d.act("stop") }
func (d webDriver) Down() *harness.Call   { return d.act("down") }

func (d webDriver) Start() *harness.Call {
	r := d.web.Post(instancePath+"/start", struct{}{})
	if r.Status == http.StatusAccepted {
		return r.Join(d.web.WaitDone(instancePath + "/events"))
	}
	return r.Call
}

func (d webDriver) Snapshot(path string) *harness.Call {
	r := d.web.Post(instancePath+"/snapshot", struct{}{})
	d.h.Must(os.WriteFile(path, r.Body, 0o600))
	return r.Call
}

func (d webDriver) upload(path string) *harness.Response {
	d.h.Helper()
	file, err := os.Open(path)
	d.h.Must(err)
	defer func() { _ = file.Close() }()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	d.h.Must(form.WriteField("name", name))
	part, err := form.CreateFormFile("file", filepath.Base(path))
	d.h.Must(err)
	_, err = io.Copy(part, file)
	d.h.Must(err)
	d.h.Must(form.Close())
	return d.web.Do(http.MethodPost, instancesPath+"/restore", form.FormDataContentType(), &body)
}

func (d webDriver) Restore(path string) *harness.Call {
	r := d.upload(path)
	if r.Status != http.StatusOK {
		d.h.Fatalf("restore: HTTP %d\n%s", r.Status, r.Body)
	}
	return r.Call
}

func (d webDriver) RestoreRefused(path string) *harness.Call {
	return d.refused(d.upload(path), "restore failed")
}

func (d webDriver) Demo(symbol, supply string) (demoToken, *harness.Call) {
	var t demoToken
	r := d.web.Post("/api/tokens/demo?instance="+name,
		map[string]string{"symbol": symbol, "initial_supply": supply})
	r.Decode(d.h, &t)
	return t, r.Call
}

func (d webDriver) RemoveRefused() *harness.Call {
	return d.refused(d.web.Do(http.MethodDelete, instancePath, "", nil), "is running")
}

func (d webDriver) Remove() *harness.Call {
	return d.web.Delete(instancePath + "?force=true").Call
}

func (d webDriver) RequireUnknown() *harness.Call {
	return d.refused(d.web.Do(http.MethodGet, instancePath, "", nil), "not registered")
}
