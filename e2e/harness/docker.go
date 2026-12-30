package harness

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

type Container struct {
	ID        string
	Name      string
	Service   string
	Image     string
	Status    string
	Health    string
	StartedAt time.Time
	OOMKilled bool
	ExitCode  int
}

type Project struct {
	h    *Harness
	Name string
}

func (h *Harness) Project(name string) Project {
	h.Helper()
	if name == "" {
		h.Fatal("instance reports no compose project")
	}
	return Project{h: h, Name: name}
}

func (h *Harness) Docker(args ...string) string {
	h.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		h.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func (p Project) label() string { return "label=com.docker.compose.project=" + p.Name }

func (p Project) Containers() map[string]Container {
	p.h.Helper()
	ids := strings.Fields(p.h.Docker("ps", "--all", "--quiet", "--no-trunc", "--filter", p.label()))
	if len(ids) == 0 {
		return nil
	}
	var inspected []struct {
		ID    string
		Name  string
		Image string
		State struct {
			Status    string
			StartedAt time.Time
			OOMKilled bool
			ExitCode  int
			Health    *struct{ Status string }
		}
		Config struct{ Labels map[string]string }
	}
	p.h.Must(json.Unmarshal([]byte(p.h.Docker(append([]string{"inspect"}, ids...)...)), &inspected))
	out := map[string]Container{}
	for _, c := range inspected {
		container := Container{
			ID: c.ID, Name: strings.TrimPrefix(c.Name, "/"),
			Service: c.Config.Labels["com.docker.compose.service"], Image: c.Image,
			Status: c.State.Status, StartedAt: c.State.StartedAt, OOMKilled: c.State.OOMKilled,
			ExitCode: c.State.ExitCode,
		}
		if c.State.Health != nil {
			container.Health = c.State.Health.Status
		}
		out[container.Service] = container
	}
	return out
}

func (p Project) Volumes() []string {
	p.h.Helper()
	return strings.Fields(p.h.Docker("volume", "ls", "--quiet", "--filter", p.label()))
}

func (p Project) Networks() []string {
	p.h.Helper()
	return strings.Fields(p.h.Docker("network", "ls", "--quiet", "--filter", p.label()))
}

func (p Project) RequireAll(status string) map[string]Container {
	p.h.Helper()
	containers := p.Containers()
	if len(containers) == 0 {
		p.h.Fatalf("project %s has no containers", p.Name)
	}
	for service, c := range containers {
		if c.Status != status {
			p.h.Fatalf("container %s is %s, want %s", service, c.Status, status)
		}
	}
	return containers
}

func (p Project) RequireHealthy(timeout time.Duration, oneShots ...string) map[string]Container {
	p.h.Helper()
	var containers map[string]Container
	p.h.Eventually(timeout, "every container is healthy", func() error {
		containers = p.Containers()
		for _, service := range oneShots {
			if c := containers[service]; c.Status != "exited" || c.ExitCode != 0 {
				return fmt.Errorf("one-shot container %s: status=%q exit=%d", service, c.Status, c.ExitCode)
			}
			delete(containers, service)
		}
		return unhealthy(containers)
	})
	return containers
}

func unhealthy(containers map[string]Container) error {
	for _, core := range []string{"canton", "splice", "postgres", "nginx"} {
		if _, ok := containers[core]; !ok {
			return fmt.Errorf("core service %s has no container", core)
		}
	}
	for service, c := range containers {
		if c.Status != "running" || (c.Health != "" && c.Health != "healthy") || c.OOMKilled {
			return fmt.Errorf("container %s: status=%s health=%q oom=%t", service, c.Status, c.Health, c.OOMKilled)
		}
	}
	return nil
}

func (p Project) RequireSameContainers(want, got map[string]Container) {
	p.h.Helper()
	ids := func(m map[string]Container) []string {
		var out []string
		for service, c := range m {
			out = append(out, service+"="+c.ID)
		}
		slices.Sort(out)
		return out
	}
	if !slices.Equal(ids(want), ids(got)) {
		p.h.Fatalf("containers were replaced\nbefore: %v\nafter:  %v", ids(want), ids(got))
	}
}

func (p Project) SaveLogs() {
	p.h.Helper()
	var b strings.Builder
	for service, c := range p.Containers() {
		out, err := exec.Command("docker", "logs", "--tail", "300", c.ID).CombinedOutput()
		fmt.Fprintf(&b, "=== %s status=%s health=%s err=%v\n%s\n", service, c.Status, c.Health, err, out)
	}
	if err := os.WriteFile(p.h.OutputPath(p.Name+"-containers.log"), []byte(b.String()), 0o644); err != nil {
		p.h.Errorf("save container logs: %v", err)
	}
}

type Bystander struct {
	h  *Harness
	id string
}

func (h *Harness) StartBystander(image string) Bystander {
	h.Helper()
	id := strings.TrimSpace(h.Docker("run", "--detach", "--entrypoint", "sleep", image, "3600"))
	h.Cleanup(func() { h.Docker("rm", "--force", id) })
	return Bystander{h: h, id: id}
}

func (b Bystander) RequireRunning() {
	b.h.Helper()
	if state := strings.TrimSpace(b.h.Docker("inspect", "--format", "{{.State.Status}}", b.id)); state != "running" {
		b.h.Fatalf("a container DevKit does not own is %s", state)
	}
}
