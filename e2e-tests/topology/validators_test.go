package topology

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"text/template"
)

const validatorPortBase = 20000

type genValidator struct {
	Name          string
	Slot          int
	AdminKey      string
	AdminAuthNone bool
}

func (v genValidator) Port(offset int) int   { return validatorPortBase + 100*v.Slot + offset }
func (v genValidator) ParticipantDB() string { return "participant-" + v.Name }
func (v genValidator) ValidatorDB() string   { return "validator-" + v.Name }
func (v genValidator) DBKey() string         { return strings.ReplaceAll(v.Name, "-", "_") }
func (v genValidator) Audience() string      { return ledgerAudience }
func (v genValidator) LedgerUser() string    { return ledgerUser }
func (v genValidator) PartyHintPrefix() string {
	return strings.ReplaceAll(v.Name, "-", "_")
}
func (v genValidator) envKey() string {
	return "DEVKIT_" + strings.ToUpper(strings.ReplaceAll(v.Name, "-", "_"))
}
func (v genValidator) SecretEnv() string    { return v.envKey() + "_ONBOARDING_SECRET" }
func (v genValidator) PartyHintEnv() string { return v.envKey() + "_PARTY_HINT" }

func genValidators(names ...string) []genValidator {
	out := make([]genValidator, len(names))
	for i, n := range names {
		out[i] = genValidator{Name: n, Slot: i}
	}
	return out
}

func participantAdminKey(major string) string {
	if major == "0.10" {
		return "admin-api.client-config.port"
	}
	return "admin-api.port"
}

func participantAdminAuthNone(major string) bool { return major == "0.10" }

func writeValidatorFixture(t *testing.T, major string, vals []genValidator) string {
	t.Helper()
	for i := range vals {
		vals[i].AdminKey = participantAdminKey(major)
		vals[i].AdminAuthNone = participantAdminAuthNone(major)
	}
	dir := t.TempDir()
	render := func(tmplName, outName string, data any) string {
		tmpl, err := template.ParseFiles(filepath.Join("testdata", "validators", tmplName))
		if err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(dir, outName)
		f, err := os.Create(out)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		if err := tmpl.Execute(f, data); err != nil {
			t.Fatal(err)
		}
		return out
	}
	render("canton.conf.tmpl", "canton.conf", vals)
	render("splice.conf.tmpl", "splice.conf", vals)
	return render("compose.yaml.tmpl", "compose.validators.yaml", struct {
		Dir        string
		Validators []genValidator
	}{dir, vals})
}

func TestParticipantAdminShapeFollowsSpliceMajor(t *testing.T) {
	for _, c := range []struct {
		major    string
		key      string
		authNone bool
	}{
		{"0.8", "admin-api.port", false},
		{"0.9", "admin-api.port", false},
		{"0.10", "admin-api.client-config.port", true},
	} {
		if got := participantAdminKey(c.major); got != c.key {
			t.Errorf("participantAdminKey(%s) = %s, want %s", c.major, got, c.key)
		}
		if got := participantAdminAuthNone(c.major); got != c.authNone {
			t.Errorf("participantAdminAuthNone(%s) = %v, want %v", c.major, got, c.authNone)
		}
	}
}

func TestValidatorFixtureRenders(t *testing.T) {
	overlay := writeValidatorFixture(t, "0.10", genValidators("alice", "bob"))
	compose, err := os.ReadFile(overlay)
	if err != nil {
		t.Fatal(err)
	}
	canton, err := os.ReadFile(filepath.Join(filepath.Dir(overlay), "canton.conf"))
	if err != nil {
		t.Fatal(err)
	}
	spliceConf, err := os.ReadFile(filepath.Join(filepath.Dir(overlay), "splice.conf"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"127.0.0.1::20101"`,
		"DEVKIT_BOB_ONBOARDING_SECRET: bob-validator-onboarding-secret",
		"DEVKIT_ALICE_PARTY_HINT: alice_${PARTY_HINT}",
		"CREATE_DATABASE_bob_validator: validator-bob",
	} {
		if !strings.Contains(string(compose), want) {
			t.Errorf("compose overlay missing %q:\n%s", want, compose)
		}
	}
	for _, want := range []string{
		"canton.participants.bob = ${_participant}",
		"ledger-api.port = 20101",
		"grpc-health-server.port = 20161",
	} {
		if !strings.Contains(string(canton), want) {
			t.Errorf("canton.conf missing %q:\n%s", want, canton)
		}
	}
	for _, want := range []string{
		"canton.validator-apps.alice-validator_backend = ${_validator_backend}",
		"onboarding.secret = ${?DEVKIT_ALICE_ONBOARDING_SECRET}",
		"admin-api.client-config.port = 20102",
		"    admin-api.auth-config.type = \"none\"\n",
		"canton.sv-apps.sv.expected-validator-onboardings = [\n" +
			"  { secret = ${APP_PROVIDER_VALIDATOR_ONBOARDING_SECRET} },\n" +
			"  { secret = ${APP_USER_VALIDATOR_ONBOARDING_SECRET} },\n" +
			"  { secret = ${DEVKIT_ALICE_ONBOARDING_SECRET} },\n" +
			"  { secret = ${DEVKIT_BOB_ONBOARDING_SECRET} },\n" +
			"]",
	} {
		if !strings.Contains(string(spliceConf), want) {
			t.Errorf("splice.conf missing %q:\n%s", want, spliceConf)
		}
	}
	for name, body := range map[string][]byte{"canton.conf": canton, "splice.conf": spliceConf} {
		if strings.Contains(string(body), "+=") {
			t.Errorf("%s appends with +=; the Splice entrypoint re-appends ADDITIONAL_CONFIG on every container start, so the include must be safe to apply twice:\n%s", name, body)
		}
	}
}

func TestAlphaEnvKeepsOnlyRunningParticipants(t *testing.T) {
	dir := t.TempDir()
	upstream := filepath.Join(dir, "upstream.env")
	if err := os.WriteFile(upstream, []byte(strings.Join([]string{
		"ADDITIONAL_CONFIG_ALPHA_VERSION_SUPPORT_GENERAL=canton.parameters.alpha-version-support=yes",
		"ADDITIONAL_CONFIG_ALPHA_VERSION_SUPPORT_PARTICIPANTS_APP_PROVIDER=canton.participants.app-provider.parameters.alpha-version-support=yes",
		"ADDITIONAL_CONFIG_ALPHA_VERSION_SUPPORT_PARTICIPANTS_APP_USER=canton.participants.app-user.parameters.alpha-version-support=yes",
		"ADDITIONAL_CONFIG_ALPHA_VERSION_SUPPORT_PARTICIPANTS_SV=canton.participants.sv.parameters.alpha-version-support=yes",
	}, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	path, err := writeAlphaEnv(upstream, dir, []string{"sv", "alice"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"ADDITIONAL_CONFIG_ALPHA_VERSION_SUPPORT_GENERAL=canton.parameters.alpha-version-support=yes",
		"ADDITIONAL_CONFIG_ALPHA_VERSION_SUPPORT_PARTICIPANTS_SV=canton.participants.sv.parameters.alpha-version-support=yes",
		"ADDITIONAL_CONFIG_ALPHA_VERSION_SUPPORT_PARTICIPANTS_ALICE=canton.participants.alice.parameters.alpha-version-support=yes",
	}, "\n") + "\n"
	if string(got) != want {
		t.Errorf("alpha env:\n%s\nwant:\n%s", got, want)
	}
}
