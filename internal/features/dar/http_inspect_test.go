package dar

import (
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darfile"
)

func TestStructuralDiff_PackageLevel(t *testing.T) {
	a := &darfile.Info{
		MainPackageID: "aaaa",
		Packages: []*darfile.PackageMeta{
			{
				IsMain:    true,
				PackageID: "aaaa",
				Name:      "demo",
				Version:   "1",
				Contents: &darfile.PackageContents{
					Modules: []darfile.ModuleContents{
						{
							Name: "M",
							Templates: []darfile.TemplateContents{
								{Name: "T1", Choices: []string{"C1", "C2"}},
							},
							Interfaces: []darfile.IfaceContents{
								{Name: "I1", Choices: []string{"X"}, Methods: []string{"m1"}},
							},
						},
					},
				},
			},
		},
	}
	b := &darfile.Info{
		MainPackageID: "bbbb",
		Packages: []*darfile.PackageMeta{
			{
				IsMain:    true,
				PackageID: "bbbb",
				Name:      "demo",
				Version:   "2",
				Contents: &darfile.PackageContents{
					Modules: []darfile.ModuleContents{
						{
							Name: "M",
							Templates: []darfile.TemplateContents{
								{Name: "T1", Choices: []string{"C1", "C3"}},
								{Name: "T2", Choices: []string{"C4"}},
							},
							Interfaces: []darfile.IfaceContents{
								{Name: "I1", Choices: []string{"X", "Y"}, Methods: []string{"m1", "m2"}},
							},
						},
						{Name: "N"},
					},
				},
			},
		},
	}

	diff := structuralDiff(a, b)

	modsAdded := diff["modules_added"].([]string)
	if len(modsAdded) != 1 || modsAdded[0] != "N" {
		t.Errorf("modules_added: want [N], got %v", modsAdded)
	}
	if rem := diff["modules_removed"].([]string); len(rem) != 0 {
		t.Errorf("modules_removed: want [], got %v", rem)
	}

	tplAdded := diff["templates_added"].([]map[string]any)
	if len(tplAdded) != 1 || tplAdded[0]["name"] != "T2" {
		t.Errorf("templates_added: want T2, got %v", tplAdded)
	}
	tplChanged := diff["templates_changed"].([]map[string]any)
	if len(tplChanged) != 1 {
		t.Fatalf("templates_changed: want 1, got %d (%v)", len(tplChanged), tplChanged)
	}
	if tplChanged[0]["name"] != "T1" {
		t.Errorf("changed template name: %v", tplChanged[0]["name"])
	}
	added := tplChanged[0]["choices_added"].([]string)
	removed := tplChanged[0]["choices_removed"].([]string)
	if len(added) != 1 || added[0] != "C3" {
		t.Errorf("choices_added: %v", added)
	}
	if len(removed) != 1 || removed[0] != "C2" {
		t.Errorf("choices_removed: %v", removed)
	}

	ifChanged := diff["interfaces_changed"].([]map[string]any)
	if len(ifChanged) != 1 {
		t.Fatalf("interfaces_changed: want 1, got %d", len(ifChanged))
	}
	if c := ifChanged[0]["choices_added"].([]string); len(c) != 1 || c[0] != "Y" {
		t.Errorf("if choices_added: %v", c)
	}
	if m := ifChanged[0]["methods_added"].([]string); len(m) != 1 || m[0] != "m2" {
		t.Errorf("if methods_added: %v", m)
	}
}

func TestIsLowerHexPackageID(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"", false},
		{"abc", false},
		{"a" + strings.Repeat("0", 64), false},
		{strings.Repeat("0", 64), true},
		{strings.Repeat("A", 64), false},
		{strings.Repeat("g", 64), false},
	}
	for _, c := range cases {
		if got := isLowerHexPackageID(c.in); got != c.want {
			t.Errorf("isLowerHexPackageID(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}
