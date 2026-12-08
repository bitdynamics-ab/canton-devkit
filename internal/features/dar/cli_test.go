package dar

import (
	"bytes"
	"strings"
	"testing"
)

func TestCommand_AllSubcommandsRegistered(t *testing.T) {
	want := []string{
		"upload", "list", "download", "info", "diff",
		"remove", "build-upload", "watch",
	}
	root := Command(false)
	got := make(map[string]bool, len(root.Commands()))
	for _, c := range root.Commands() {
		got[c.Name()] = true
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("dar subcommand %q missing from Command()", w)
		}
	}
	if len(got) < len(want) {
		t.Errorf("got %d subcommands, want at least %d (%v)",
			len(got), len(want), want)
	}
}

func TestCommand_RootHelpMentionsKeyVerbs(t *testing.T) {
	root := Command(false)
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	if err := root.Help(); err != nil {
		t.Fatalf("Help(): %v", err)
	}
	help := buf.String()
	for _, verb := range []string{"upload", "list", "info", "diff"} {
		if !strings.Contains(help, verb) {
			t.Errorf("help text missing verb %q\n%s", verb, help)
		}
	}
}

func TestUploadHelpUsesShortInstanceDescription(t *testing.T) {
	root := Command(false)
	root.SetArgs([]string{"upload", "--help"})
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	if err := root.Execute(); err != nil {
		t.Fatalf("Execute(): %v", err)
	}
	help := buf.String()
	if !strings.Contains(help, "DevKit LocalNet instance name") {
		t.Fatalf("help text missing short --instance description\n%s", help)
	}
	if strings.Contains(help, "resolves --admin-host + --token") {
		t.Fatalf("help text contains overly detailed --instance description\n%s", help)
	}
}

func TestSubcommandHelpAvoidsRPCImplementationDetails(t *testing.T) {
	commands := [][]string{
		{"upload", "--help"},
		{"list", "--help"},
		{"info", "--help"},
		{"remove", "--help"},
	}
	for _, args := range commands {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			root := Command(false)
			root.SetArgs(args)
			var buf bytes.Buffer
			root.SetOut(&buf)
			root.SetErr(&buf)
			if err := root.Execute(); err != nil {
				t.Fatalf("Execute(): %v", err)
			}
			help := buf.String()
			for _, unwanted := range []string{
				"PackageService",
				"ValidateDar",
				"UploadDar",
				"RemoveDar",
				"UnvetDar",
				"GetPackageReferences",
			} {
				if strings.Contains(help, unwanted) {
					t.Errorf("help text should not expose implementation detail %q\nfull:\n%s", unwanted, help)
				}
			}
		})
	}
}

func TestUpload_RequiresArg(t *testing.T) {
	root := Command(false)
	root.SetArgs([]string{"upload"})
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	err := root.Execute()
	if err == nil {
		t.Fatal("expected error for missing DAR path arg")
	}
}

func TestDownload_RequiresArg(t *testing.T) {
	root := Command(false)
	root.SetArgs([]string{"download"})
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	err := root.Execute()
	if err == nil {
		t.Fatal("expected error for missing package-id arg")
	}
}

func TestInfo_RequiresArg(t *testing.T) {
	root := Command(false)
	root.SetArgs([]string{"info"})
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	err := root.Execute()
	if err == nil {
		t.Fatal("expected error for missing arg")
	}
}
