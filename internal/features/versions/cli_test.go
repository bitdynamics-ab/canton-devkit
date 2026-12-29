package versions

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func TestRenderVersions_TextShowsChannelAndImageRepo(t *testing.T) {
	rows := []splice.VersionStatus{
		{
			Tag:              "0.6.4",
			Status:           splice.StatusSupported,
			CataloguedCommit: "578b7822d62947763a48334d556aefebc7ffacec",
			Major:            "0.6",
		},
		{
			Tag:              "token-standard-v2",
			Status:           splice.StatusSupported,
			CataloguedCommit: "de911e38af78ec79b6f0e6a9515e104b1e4c3d62",
			Major:            "0.6",
			Channel:          "alpha",
			ImageRepo:        "ghcr.io/digital-asset/decentralized-canton-sync-dev/docker",
		},
	}

	var out bytes.Buffer
	if err := renderVersions(&out, versionsResponse(rows, true, ""), "text"); err != nil {
		t.Fatalf("renderVersions: %v", err)
	}
	text := out.String()
	for _, want := range []string{
		"TAG",
		"CHANNEL",
		"image_repo=ghcr.io/digital-asset/decentralized-canton-sync-dev/docker",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text output missing %q\nfull:\n%s", want, text)
		}
	}
	if !lineContainsFields(text, "0.6.4", "supported", "stable") {
		t.Errorf("0.6.4 row missing stable channel\nfull:\n%s", text)
	}
	if !lineContainsFields(text, "token-standard-v2", "supported", "alpha") {
		t.Errorf("token-standard-v2 row missing alpha channel\nfull:\n%s", text)
	}
}

func TestRenderVersions_JSONIncludesChannelAndImageRepo(t *testing.T) {
	rows := []splice.VersionStatus{{
		Tag:              "token-standard-v2",
		Status:           splice.StatusSupported,
		CataloguedCommit: "de911e38af78ec79b6f0e6a9515e104b1e4c3d62",
		Major:            "0.6",
		Channel:          "alpha",
		ImageRepo:        "ghcr.io/digital-asset/decentralized-canton-sync-dev/docker",
	}}

	var out bytes.Buffer
	if err := renderVersions(&out, versionsResponse(rows, true, ""), "json"); err != nil {
		t.Fatalf("renderVersions: %v", err)
	}
	var got types.SpliceVersionsResponse
	dec := json.NewDecoder(&out)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if got.SchemaVersion != types.SchemaVersion {
		t.Errorf("schema_version = %d, want %d", got.SchemaVersion, types.SchemaVersion)
	}
	if got.LatestAlias != splice.LatestAlias {
		t.Errorf("latest_alias = %q, want %q", got.LatestAlias, splice.LatestAlias)
	}
	if len(got.Versions) != 1 {
		t.Fatalf("decoded %d versions, want 1", len(got.Versions))
	}
	v := got.Versions[0]
	if v.Channel != "alpha" {
		t.Errorf("channel = %q, want alpha", v.Channel)
	}
	if v.ImageRepo != "ghcr.io/digital-asset/decentralized-canton-sync-dev/docker" {
		t.Errorf("image_repo = %q", v.ImageRepo)
	}
	if v.Commit != "de911e38af78ec79b6f0e6a9515e104b1e4c3d62" {
		t.Errorf("commit = %q", v.Commit)
	}
}

func TestRenderCatalogueOnly_PropagatesAlphaMetadata(t *testing.T) {
	splice.SupportedVersions["alpha-build"] = splice.Version{Tag: "alpha-build", Commit: "abc123", Major: "0.11", Channel: "alpha", ImageRepo: "ghcr.io/example/dev"}
	t.Cleanup(func() { delete(splice.SupportedVersions, "alpha-build") })
	var out bytes.Buffer
	if err := renderVersions(&out, catalogueOnlyResponse(""), "json"); err != nil {
		t.Fatalf("renderVersions: %v", err)
	}
	var resp types.SpliceVersionsResponse
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("decode json: %v\n%s", err, out.String())
	}
	if resp.UpstreamFetched {
		t.Error("upstream_fetched = true for a catalogue-only response")
	}
	for _, row := range resp.Versions {
		if row.Tag != "alpha-build" {
			continue
		}
		if row.Channel != "alpha" {
			t.Errorf("channel = %q, want alpha", row.Channel)
		}
		if row.ImageRepo != "ghcr.io/example/dev" {
			t.Errorf("image_repo = %q", row.ImageRepo)
		}
		return
	}
	t.Fatal("alpha-build missing from catalogue-only output")
}

func lineContainsFields(text string, fields ...string) bool {
	for _, line := range strings.Split(text, "\n") {
		ok := true
		for _, field := range fields {
			if !strings.Contains(line, field) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}
