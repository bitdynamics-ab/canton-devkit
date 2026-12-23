package localnetconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validateSrc(t *testing.T, src string, env ValidateEnv) []string {
	t.Helper()
	f := parseOK(t, src)
	var out []string
	for _, is := range Validate(f, env) {
		out = append(out, string(is.Severity)+" "+is.Path+": "+is.Message)
	}
	return out
}

type validateCase struct {
	name string
	src  string
	want []string
}

func runValidateCases(t *testing.T, cases []validateCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := validateSrc(t, "version: 1\n"+tc.src, ValidateEnv{})
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("issues:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
		})
	}
}

func TestValidateSpliceVersion(t *testing.T) {
	unsupported := "(supported: Splice 0.9, 0.10 and 0.11; qualification targets: 0.10.2, 0.10.3, 0.10.4, 0.10.6, 0.11.0)"
	runValidateCases(t, []validateCase{
		{"omitted, with a qualified default", "", nil},
		{"qualified", "spliceVersion: 0.10.2\n", nil},
		{"target not yet qualified", "spliceVersion: 0.10.4\n", []string{"warning spliceVersion: 0.10.4 has not passed the acceptance run yet (qualified: 0.10.2)"}},
		{"other 0.10 patch", "spliceVersion: 0.10.1\n", []string{"warning spliceVersion: 0.10.1 is selectable but not a qualification target (targets: 0.10.2, 0.10.3, 0.10.4, 0.10.6, 0.11.0; qualified: 0.10.2)"}},
		{"0.11 target not yet qualified", "spliceVersion: 0.11.0\n", []string{"warning spliceVersion: 0.11.0 has not passed the acceptance run yet (qualified: 0.10.2)"}},
		{"0.12 line", "spliceVersion: 0.12.0\n", []string{"error spliceVersion: 0.12.0 cannot be used with LocalNet config files " + unsupported}},
		{"0.9 line", "spliceVersion: 0.9.4\n", []string{"warning spliceVersion: 0.9.4 is selectable but not a qualification target (targets: 0.10.2, 0.10.3, 0.10.4, 0.10.6, 0.11.0; qualified: 0.10.2)"}},
		{"0.8 line", "splice: 0.8.3\n", []string{"error spliceVersion: 0.8.3 cannot be used with LocalNet config files " + unsupported}},
		{"0.6 line", "spliceVersion: 0.6.12\n", []string{"error spliceVersion: 0.6.12 cannot be used with LocalNet config files " + unsupported}},
		{"alias", "spliceVersion: latest\n", []string{`error spliceVersion: "latest" is not a Splice release; use MAJOR.MINOR.PATCH, for example 0.10.2`}},
		{"no patch", "spliceVersion: 0.10\n", []string{`error spliceVersion: "0.10" is not a Splice release; use MAJOR.MINOR.PATCH, for example 0.10.2`}},
		{"snapshot", "spliceVersion: 0.10.3-snapshot.1\n", []string{`error spliceVersion: "0.10.3-snapshot.1" is not a Splice release; use MAJOR.MINOR.PATCH, for example 0.10.2`}},
	})
}

func TestValidateTopLevelKeys(t *testing.T) {
	runValidateCases(t, []validateCase{
		{"instance name", "name: dvp-lab\n", nil},
		{"bad instance name", "name: Dvp_Lab\n", []string{`error name: "Dvp_Lab" is not a valid instance name (1-63 lowercase letters, digits or hyphens, starting and ending with a letter or digit)`}},
		{"basePort", "basePort: 6000\n", nil},
		{"basePort too low", "basePort: 80\n", []string{"error basePort: must be between 1024 and 60000"}},
		{"basePort too high", "basePort: 60001\n", []string{"error basePort: must be between 1024 and 60000"}},
		{"auth hs256", "auth: {mode: unsafe-hs256}\n", nil},
		{"auth oauth2", "auth: {mode: oauth2}\n", []string{`error auth.mode: "oauth2" is not available yet; LocalNet uses HS256 with the secret "unsafe"`}},
		{"auth unknown", "auth: {mode: jwks}\n", []string{`error auth.mode: unknown mode "jwks" (supported: unsafe-hs256)`}},
		{"auth keycloak", "auth: {keycloak: {admin: a, password: b}}\n", []string{"warning auth.keycloak: ignored, because DevKit runs Splice LocalNet's HS256 auth"}},
		{"remote", "remote: {host: vps.example.com, user: ubuntu, port: 22}\n", nil},
		{"remote ipv6", "remote: {host: '2001:db8::1', user: ubuntu}\n", nil},
		{"remote bad host", "remote: {host: 'my vps', user: ubuntu}\n", []string{`error remote.host: "my vps" is not a hostname or IP address`}},
		{"remote bad label", "remote: {host: -vps.example.com, user: ubuntu}\n", []string{`error remote.host: "-vps.example.com" is not a hostname or IP address`}},
		{"remote long host", "remote: {host: " + strings.Repeat("a.", 127) + "a, user: ubuntu}\n", []string{`error remote.host: "` + strings.Repeat("a.", 127) + `a" is not a hostname or IP address`}},
		{"remote bad user", "remote: {host: vps, user: 'root@vps'}\n", []string{`error remote.user: "root@vps" is not a valid SSH user name`}},
		{"remote bad port", "remote: {host: vps, user: ubuntu, port: 70000}\n", []string{"error remote.port: must be between 1 and 65535"}},
	})
}

func TestValidateDedicatedSynchronizers(t *testing.T) {
	member := "validators: [{name: v1, synchronizers: [{name: s1}]}]\n"
	runValidateCases(t, []validateCase{
		{"declared and used", "dedicatedSynchronizers: {s1: {}}\n" + member, nil},
		{"unused", "dedicatedSynchronizers: {s1: {}, s2: {}}\n" + member, []string{"warning dedicatedSynchronizers.s2: no validator connects to it"}},
		{"too many", "dedicatedSynchronizers: {s1: {}, s2: {}, s3: {}, s4: {}, s5: {}}\nvalidators: [{name: v1, synchronizers: [{name: s1}, {name: s2}, {name: s3}, {name: s4}, {name: s5}]}]\n",
			[]string{"error dedicatedSynchronizers: at most 4 dedicated synchronizers are supported (got 5)"}},
		{"global is reserved", "dedicatedSynchronizers: {global: {}}\n", []string{"error dedicatedSynchronizers.global: reserved name"}},
		{"app is reserved", "dedicatedSynchronizers: {app: {}, s1: {}}\n" + member, []string{
			"error dedicatedSynchronizers.app: reserved name",
			"warning dedicatedSynchronizers.app: no validator connects to it",
		}},
		{"bad name", "dedicatedSynchronizers: {S1: {}, " + strings.Repeat("s", 21) + ": {}}\nvalidators: [{name: v1, synchronizers: [{name: S1}, {name: " + strings.Repeat("s", 21) + "}]}]\n", []string{
			`error dedicatedSynchronizers.S1: synchronizer names start with a lowercase letter and use only lowercase letters, digits and hyphens, at most 20 characters (Canton limits "<name>-sequencer" to 30)`,
			`error dedicatedSynchronizers.` + strings.Repeat("s", 21) + `: synchronizer names start with a lowercase letter and use only lowercase letters, digits and hyphens, at most 20 characters (Canton limits "<name>-sequencer" to 30)`,
		}},
		{"20 characters", "dedicatedSynchronizers: {" + strings.Repeat("s", 20) + ": {}}\nvalidators: [{name: v1, synchronizers: [{name: " + strings.Repeat("s", 20) + "}]}]\n", nil},
		{"alias", "dedicatedSynchronizers: {s1: {alias: private}}\n" + member, nil},
		{"alias global", "dedicatedSynchronizers: {s1: {alias: global}}\n" + member, []string{"error dedicatedSynchronizers.s1.alias: reserved name"}},
		{"alias app", "dedicatedSynchronizers: {s1: {alias: app}}\n" + member, []string{"error dedicatedSynchronizers.s1.alias: reserved name"}},
		{"bad alias", "dedicatedSynchronizers: {s1: {alias: Private}}\n" + member, []string{"error dedicatedSynchronizers.s1.alias: aliases follow the same rule as synchronizer names"}},
		{"duplicate alias", "dedicatedSynchronizers: {s1: {}, s2: {alias: s1}}\nvalidators: [{name: v1, synchronizers: [{name: s1}, {name: s2}]}]\n",
			[]string{`error dedicatedSynchronizers.s2: duplicate synchronizer alias "s1" (also used by s1)`}},
		{"app-synchronizer keeps its alias", "dedicatedSynchronizers: {app-synchronizer: {alias: app}}\nvalidators: [{name: app-provider, synchronizers: [{name: app-synchronizer}]}]\n",
			[]string{"error dedicatedSynchronizers.app-synchronizer.alias: the upstream app-synchronizer keeps its alias"}},
		{"app-synchronizer needs app-provider", "dedicatedSynchronizers: {app-synchronizer: {}}\nvalidators: [{name: v1, synchronizers: [{name: app-synchronizer}]}]\n",
			[]string{`error dedicatedSynchronizers.app-synchronizer: needs validator "app-provider" (its sequencer and mediator live in the app-provider config)`}},
		{"app-synchronizer with the default validators", "dedicatedSynchronizers: {app-synchronizer: {}}\nsv: {synchronizers: [{name: app-synchronizer}]}\n", nil},
		{"sv connects", "dedicatedSynchronizers: {s1: {}}\nsv: {synchronizers: [{name: s1, priority: 3}]}\n", nil},
		{"sv unknown synchronizer", "sv: {synchronizers: [{name: s1}]}\n", []string{`error sv.synchronizers[0].name: unknown synchronizer "s1" (no dedicatedSynchronizers are declared)`}},
	})
}

func TestValidateValidators(t *testing.T) {
	runValidateCases(t, []validateCase{
		{"count", "validators: 3\n", nil},
		{"zero", "validators: 0\n", []string{"error validators: must be at least 1"}},
		{"too many by count", "validators: 11\n", []string{"error validators: at most 10 validators are supported (got 11)"}},
		{"huge count", "validators: 5000000000\n", []string{"error validators: at most 10 validators are supported (got 5000000000)"}},
		{"too many in a list", "validators: [" + strings.Repeat("{name: v}, ", 10) + "{name: v}]\n", []string{"error validators: at most 10 validators are supported (got 11)"}},
		{"empty list", "validators: []\n", []string{"error validators: must not be empty"}},
		{"upstream names", "validators: [{name: app-provider}, {name: app-user}, {name: users-val}]\n", nil},
		{"12 characters", "validators: [{name: twelvecharss}]\n", nil},
		{"13 characters", "validators: [{name: thirteenchars}]\n", []string{`error validators[0].name: "thirteenchars" has 13 characters; validator names have at most 12, because Splice names the backend "<name>-validator_backend" and Canton limits node names to 30`}},
		{"sv", "validators: [{name: sv}, {name: SV}]\n", []string{
			`error validators[0].name: "sv" is reserved for the Super Validator`,
			`error validators[1].name: "sv" is reserved for the Super Validator`,
		}},
		{"Splice's Canton nodes", "validators: [{name: sequencer}, {name: mediator}, {name: app-sequencer}, {name: app-mediator}]\n", []string{
			`error validators[0].name: "sequencer" is reserved for a Canton node that Splice LocalNet runs`,
			`error validators[1].name: "mediator" is reserved for a Canton node that Splice LocalNet runs`,
			`error validators[2].name: "app-sequencer" is reserved for a Canton node that Splice LocalNet runs`,
			`error validators[3].name: "app-mediator" is reserved for a Canton node that Splice LocalNet runs`,
		}},
		{"names of the Canton console", "validators: [{name: participants}, {name: sequencers}, {name: mediators}, {name: nodes}]\n", []string{
			`error validators[0].name: "participants" is reserved for the Canton console`,
			`error validators[1].name: "sequencers" is reserved for the Canton console`,
			`error validators[2].name: "mediators" is reserved for the Canton console`,
			`error validators[3].name: "nodes" is reserved for the Canton console`,
		}},
		{"a synchronizer's Canton nodes", "dedicatedSynchronizers: {s1: {}, long: {alias: s2}}\nvalidators: [{name: s1-sequencer, synchronizers: [{name: s1}, {name: long}]}, {name: s2-mediator}, {name: s3-mediator}]\n", []string{
			`error validators[0].name: "s1-sequencer" is the name of a Canton node that synchronizer "s1" runs`,
			`error validators[1].name: "s2-mediator" is the name of a Canton node that synchronizer "long" runs`,
		}},
		{"nodes of no declared synchronizer", "validators: [{name: s1-sequencer}, {name: s1-mediator}, {name: node}]\n", nil},
		{"uppercase", "validators: [{name: App}]\n", []string{`error validators[0].name: "App" must be lowercase; use "app"`}},
		{"pattern", "validators: [{name: 1abc}, {name: a_b}, {name: a.b}]\n", []string{
			"error validators[0].name: validator names start with a letter and use only lowercase letters, digits and hyphens",
			"error validators[1].name: validator names start with a letter and use only lowercase letters, digits and hyphens",
			"error validators[2].name: validator names start with a letter and use only lowercase letters, digits and hyphens",
		}},
		{"duplicate", "validators: [{name: a}, {name: b}, {name: a}]\n", []string{`error validators[2].name: duplicate validator name "a" (same as validators[0])`}},
	})
}

func TestValidateConnections(t *testing.T) {
	syncs := "dedicatedSynchronizers: {private-sync-1: {}}\n"
	runValidateCases(t, []validateCase{
		{"unknown", syncs + "validators: [{name: v1, synchronizers: [{name: private-sync-1}]}, {name: v2, synchronizers: [{name: privat-sync-1}]}]\n",
			[]string{`error validators[1].synchronizers[0].name: unknown synchronizer "privat-sync-1" (declared: private-sync-1)`}},
		{"global", syncs + "validators: [{name: v1, synchronizers: [{name: global}, {name: private-sync-1}]}]\n",
			[]string{"error validators[0].synchronizers[0].name: every participant is always connected to the Global synchronizer; list only dedicated synchronizers"}},
		{"twice", syncs + "validators: [{name: v1, synchronizers: [{name: private-sync-1}, {name: private-sync-1}]}]\n",
			[]string{`error validators[0].synchronizers[1].name: "private-sync-1" is listed twice`}},
		{"priority range", syncs + "validators: [{name: v1, synchronizers: [{name: private-sync-1, priority: 1000}]}, {name: v2, synchronizers: [{name: private-sync-1, priority: -1}]}, {name: v3, synchronizers: [{name: private-sync-1, priority: 1001}]}]\n",
			[]string{
				"error validators[1].synchronizers[0].priority: must be between 0 and 1000",
				"error validators[2].synchronizers[0].priority: must be between 0 and 1000",
			}},
	})
}

func TestValidateParties(t *testing.T) {
	party := func(fields string) string { return "validators: [{name: v1, parties: [{" + fields + "}]}]\n" }
	cases := []validateCase{
		{"duplicate hint", "validators: [{name: v1, parties: [{hint: a}, {hint: a}]}, {name: v2, parties: [{hint: a}]}]\n",
			[]string{`error validators[0].parties[1].hint: duplicate party hint "a" (same as parties[0])`}},
		{"display name", party("hint: a, displayName: Alice"), []string{"warning validators[0].parties[0].displayName: ignored, because Ledger API party allocation takes no display name"}},
		{"long display name", party("hint: a, displayName: " + strings.Repeat("x", 256)), []string{
			"warning validators[0].parties[0].displayName: ignored, because Ledger API party allocation takes no display name",
			"error validators[0].parties[0].displayName: must be at most 255 characters",
		}},
	}
	for _, ok := range []string{"alice-1", "'Alice Smith'", "1bob", "'a_b:c'", strings.Repeat("a", 185)} {
		cases = append(cases, validateCase{"hint " + ok, party("hint: " + ok), nil})
	}
	for _, bad := range []string{"bob.smith", "alicé", strings.Repeat("a", 186)} {
		cases = append(cases, validateCase{"hint " + bad, party("hint: " + bad),
			[]string{`error validators[0].parties[0].hint: "` + bad + `" is not a Canton party hint: 1 to 185 letters, digits, spaces, colons, hyphens or underscores`}})
	}
	cases = append(cases,
		validateCase{"hint with ::", party("hint: 'ops::x'"), []string{`error validators[0].parties[0].hint: "ops::x" contains "::", which Canton reserves to separate the hint from the namespace`}},
		validateCase{"hint ending in :", party("hint: 'ops:'"), []string{`error validators[0].parties[0].hint: "ops:" ends in ":", so the party id "<hint>::<namespace>" would not read back as this hint`}},
	)
	for _, ok := range []string{"1000", "0.0000000001", "1000000000", "'12.50'"} {
		cases = append(cases, validateCase{"amulets " + ok, party("hint: a, amulets: " + ok), nil})
	}
	for _, bad := range []string{"0", "-5", "1.12345678901", "1e3", "abc"} {
		cases = append(cases, validateCase{"amulets " + bad, party("hint: a, amulets: " + bad),
			[]string{"error validators[0].parties[0].amulets: must be a positive Amulet amount with at most 10 decimals"}})
	}
	cases = append(cases, validateCase{"amulets above the cap", party("hint: a, amulets: 1000000000.5"),
		[]string{"error validators[0].parties[0].amulets: must be at most 1000000000"}})
	runValidateCases(t, cases)
}

func TestValidateUsers(t *testing.T) {
	user := func(fields string) string { return "validators: [{name: v1, users: [{" + fields + "}]}]\n" }
	cases := []validateCase{
		{"full user", user("id: issuer-app, primaryParty: issuer, rights: [ParticipantAdmin, CanActAsAnyParty], parties: [{hint: bob, rights: [CanReadAs, CanExecuteAs]}]"), nil},
		{"ledger admin", user("id: ledger-api-user"), []string{`error validators[0].users[0].id: "ledger-api-user" is reserved for the participant's admin user`}},
		{"wallet admin", user("id: v1"), []string{`error validators[0].users[0].id: "v1" is reserved for the validator's wallet admin user`}},
		{"duplicate", "validators: [{name: v1, users: [{id: ops}, {id: ops}]}, {name: v2, users: [{id: ops}]}]\n",
			[]string{`error validators[0].users[1].id: duplicate user id "ops" (same as users[0])`}},
		{"unknown right", user("id: ops, rights: [Admin]"), []string{
			"error validators[0].users[0].rights[0]: unknown right \"Admin\" (expected one of: ParticipantAdmin, CanActAs, CanReadAs, CanExecuteAs, CanReadAsAnyParty, CanExecuteAsAnyParty, CanActAsAnyParty, IdentityProviderAdmin)",
		}},
		{"funding through a declared user", "validators: [{name: v1, parties: [{hint: 'big spender', amulets: 5}], users: [{id: spender, primaryParty: 'big spender'}]}]\n", nil},
		{"funding through an implicit user", "validators: [{name: v1, parties: [{hint: alice, amulets: 5}]}]\n", nil},
		{"implicit user that is not a user id", "validators: [{name: v1, parties: [{hint: 'big spender', amulets: 5}]}]\n", []string{
			`error validators[0].parties[0].amulets: funding "big spender" needs a wallet user, and "big spender" cannot be one; declare a user with primaryParty: big spender`,
		}},
		{"implicit user named after the validator", "validators: [{name: v1, parties: [{hint: v1, amulets: 5}]}]\n", []string{
			`error validators[0].parties[0].amulets: funding "v1" needs a wallet user, and "v1" cannot be one; declare a user with primaryParty: v1`,
		}},
		{"implicit user taken", "validators: [{name: v1, parties: [{hint: alice, amulets: 5}], users: [{id: alice, primaryParty: bob}]}]\n", []string{
			`error validators[0].parties[0].amulets: funding "alice" onboards a wallet user named "alice", which the users list already declares with another primary party; set its primaryParty to alice`,
		}},
		{"party right without a primary party", user("id: ops, rights: [CanReadAsAnyParty, CanReadAs]"), []string{
			`error validators[0].users[0].rights[1]: CanReadAs applies to the primary party, so set primaryParty or list the party under parties`,
		}},
		{"participant right on a party", user("id: ops, parties: [{hint: a, rights: [ParticipantAdmin]}]"), []string{
			`error validators[0].users[0].parties[0].rights[0]: unknown right "ParticipantAdmin" (expected one of: CanActAs, CanReadAs, CanExecuteAs)`,
		}},
		{"bad party references", user("id: ops, primaryParty: 'a::b', parties: [{hint: bob.smith}]"), []string{
			`error validators[0].users[0].primaryParty: "a::b" contains "::", which Canton reserves to separate the hint from the namespace`,
			`error validators[0].users[0].parties[0].hint: "bob.smith" is not a Canton party hint: 1 to 185 letters, digits, spaces, colons, hyphens or underscores`,
		}},
	}
	for _, ok := range []string{"a", "Alice", "'ops|team(1)'", "ops@corp.example", strings.Repeat("a", 128)} {
		cases = append(cases, validateCase{"id " + ok, user("id: " + ok), nil})
	}
	for _, bad := range []string{"'has space'", "opsé", strings.Repeat("a", 129)} {
		shown := strings.Trim(bad, "'")
		cases = append(cases, validateCase{"id " + bad, user("id: " + bad),
			[]string{`error validators[0].users[0].id: "` + shown + "\" is not a Canton user id: 1 to 128 letters, digits or @^$.!`-#+'~_|:()"}})
	}
	runValidateCases(t, cases)
}

func TestValidatePackages(t *testing.T) {
	syncs := "dedicatedSynchronizers: {s1: {}}\nvalidators: [{name: provider, synchronizers: [{name: s1}]}, {name: trader}]\n"
	runValidateCases(t, []validateCase{
		{"dar and project", syncs + "packages: [{dar: a.dar}, {project: .}, {name: c, dar: c.dar, uploadTo: [sv, trader], vet: {global: [sv, trader]}}]\n", nil},
		{"both", syncs + "packages: [{dar: a.dar, project: .}]\n", []string{"error packages[0]: set exactly one of dar, project"}},
		{"neither", syncs + "packages: [{name: a}]\n", []string{"error packages[0]: set exactly one of dar, project"}},
		{"duplicate name", syncs + "packages: [{name: app, project: .}, {name: app, project: other}]\n", []string{`error packages[1].name: package name "app" is already used by packages[0]; set a different name`}},
		{"same project twice", syncs + "packages: [{project: a/daml}, {project: ./a/daml}]\n", []string{`error packages[1].project: package name "a/daml" is already used by packages[0]; set a different name`}},
		{"same folder name, files not readable", syncs + "packages: [{project: a/daml}, {project: b/daml}]\n", nil},
		{"duplicate file name", syncs + "packages: [{dar: a/token.dar}, {dar: b/token.dar}]\n", []string{`error packages[1].dar: package name "token" is already used by packages[0]; set a different name`}},
		{"empty uploadTo", syncs + "packages: [{dar: a.dar, uploadTo: []}]\n", []string{"error packages[0].uploadTo: must not be empty; omit uploadTo to upload to every validator"}},
		{"unknown target", syncs + "packages: [{dar: a.dar, uploadTo: [sv, nope]}]\n", []string{`error packages[0].uploadTo[1]: unknown upload target "nope" (expected sv or a validator: provider, trader)`}},
		{"target twice", syncs + "packages: [{dar: a.dar, uploadTo: [trader, trader]}]\n", []string{`error packages[0].uploadTo[1]: "trader" is listed twice`}},
		{"count form targets", "validators: 2\npackages: [{dar: a.dar, uploadTo: [validator-2]}, {dar: b.dar, uploadTo: [validator-3]}]\n",
			[]string{`error packages[1].uploadTo[0]: unknown upload target "validator-3" (expected sv or a validator: validator-1, validator-2)`}},
		{"default targets", "packages: [{dar: a.dar, uploadTo: [app-user]}]\n", nil},
		{"vet unknown synchronizer", syncs + "packages: [{dar: a.dar, vet: {s2: [provider]}}]\n", []string{`error packages[0].vet.s2: unknown synchronizer "s2" (global or declared: s1)`}},
		{"vet outside uploadTo", syncs + "packages: [{dar: a.dar, uploadTo: [provider], vet: {global: [trader]}}]\n", []string{`error packages[0].vet.global[0]: "trader" is not an upload target of this package (uploadTo: provider)`}},
		{"vet not connected", syncs + "packages: [{dar: a.dar, vet: {s1: [provider, trader]}}]\n", []string{`error packages[0].vet.s1[1]: "trader" is not connected to s1`}},
		{"vet twice", syncs + "packages: [{dar: a.dar, vet: {s1: [provider, provider]}}]\n", []string{`error packages[0].vet.s1[1]: "provider" is listed twice`}},
		{"vet nobody", syncs + "packages: [{dar: a.dar, vet: {s1: []}}]\n", nil},
	})
}

func TestValidateResolvesPackagePaths(t *testing.T) {
	yamlDir, workDir := t.TempDir(), t.TempDir()
	write := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(yamlDir, "deps", "token.dar"))
	write(filepath.Join(workDir, "cwd.dar"))
	write(filepath.Join(yamlDir, "app", "daml.yaml"))
	write(filepath.Join(workDir, "multi", "multi-package.yaml"))
	write(filepath.Join(yamlDir, "empty", "README"))
	abs := filepath.Join(workDir, "cwd.dar")
	src := "version: 1\npackages:\n" +
		"  - dar: deps/token.dar\n" +
		"  - dar: cwd.dar\n" +
		"  - {name: abs, dar: '" + abs + "'}\n" +
		"  - project: app\n" +
		"  - project: multi\n" +
		"  - dar: missing.dar\n" +
		"  - {name: dir, dar: deps}\n" +
		"  - project: empty\n" +
		"  - project: nowhere\n"
	got := validateSrc(t, src, ValidateEnv{Dirs: []string{yamlDir, workDir}})
	dirs := yamlDir + ", " + workDir
	want := []string{
		"error packages[5].dar: missing.dar not found (looked in " + dirs + ")",
		"error packages[6].dar: deps is a directory; use project for a Daml project",
		"error packages[7].project: no daml.yaml or multi-package.yaml in " + filepath.Join(yamlDir, "empty"),
		"error packages[8].project: project directory nowhere not found (looked in " + dirs + ")",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("issues:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if got := validateSrc(t, src, ValidateEnv{}); len(got) != 0 {
		t.Errorf("without dirs the relative paths are not checked: %v", got)
	}
}

func TestValidateChecksAbsolutePathsWithoutDirs(t *testing.T) {
	dir := t.TempDir()
	missing, empty := filepath.Join(dir, "gone.dar"), filepath.Join(dir, "empty")
	writeFile(t, filepath.Join(empty, "README"), "")
	src := "version: 1\npackages:\n" +
		"  - dar: '" + missing + "'\n" +
		"  - {name: folder, dar: '" + empty + "'}\n" +
		"  - project: '" + empty + "'\n" +
		"  - project: '" + filepath.Join(dir, "nowhere") + "'\n"
	want := []string{
		"error packages[0].dar: " + missing + " not found",
		"error packages[1].dar: " + empty + " is a directory; use project for a Daml project",
		"error packages[2].project: no daml.yaml or multi-package.yaml in " + empty,
		"error packages[3].project: project directory " + filepath.Join(dir, "nowhere") + " not found",
	}
	for _, dirs := range [][]string{nil, {t.TempDir()}} {
		if got := validateSrc(t, src, ValidateEnv{Dirs: dirs}); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("with dirs %v:\n  %s\nwant:\n  %s", dirs, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
		}
	}
}

func TestValidateNamesProjectsAfterTheirDamlYAML(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "licensing", "daml", "daml.yaml"), "name: licensing\nversion: 1.0.0\n")
	writeFile(t, filepath.Join(dir, "settlement", "daml", "daml.yaml"), "name: settlement\nversion: 1.0.0\n")
	writeFile(t, filepath.Join(dir, "fork", "daml.yaml"), "name: licensing\nversion: 2.0.0\n")
	writeFile(t, filepath.Join(dir, "x", "mono", "multi-package.yaml"), "packages: []\n")
	writeFile(t, filepath.Join(dir, "y", "mono", "multi-package.yaml"), "packages: []\n")
	clash := func(name string) string {
		return `error packages[1].project: package name "` + name + `" is already used by packages[0]; set a different name`
	}
	for _, tc := range []struct {
		name, packages, want string
	}{
		{"same folder, different names", "{project: licensing/daml}, {project: settlement/daml}", ""},
		{"different folders, same name", "{project: licensing/daml}, {project: fork}", clash("licensing")},
		{"same name, named apart", "{project: licensing/daml}, {name: fork, project: fork}", ""},
		{"multi-package folders", "{project: x/mono}, {project: y/mono}", clash("mono")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := validateSrc(t, "version: 1\npackages: ["+tc.packages+"]\n", ValidateEnv{Dirs: []string{dir}})
			if strings.Join(got, "\n") != tc.want {
				t.Errorf("issues = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValidateIssuesCarryPositions(t *testing.T) {
	f := parseOK(t, "version: 1\ndedicatedSynchronizers:\n  private-sync-1: {}\nvalidators:\n  - name: trader\n    synchronizers:\n      - name: privat-sync-1\n")
	got := issueLines(Validate(f, ValidateEnv{}))
	want := []string{
		"warning 3:3: dedicatedSynchronizers.private-sync-1: no validator connects to it",
		`error 7:9: validators[0].synchronizers[0].name: unknown synchronizer "privat-sync-1" (declared: private-sync-1)`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("issues:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestValidateRequiresASpliceVersionBeforeAReleaseQualifies(t *testing.T) {
	withQualified(t)
	runValidateCases(t, []validateCase{
		{"omitted", "", []string{"error spliceVersion: set spliceVersion: no Splice release has passed the acceptance run yet, so there is no default (targets: 0.10.2, 0.10.3, 0.10.4, 0.10.6, 0.11.0)"}},
		{"candidate", "spliceVersion: 0.10.4\n", []string{"warning spliceVersion: 0.10.4 has not passed the acceptance run yet (qualified: none yet)"}},
		{"alias", "spliceVersion: latest\n", []string{`error spliceVersion: "latest" is not a Splice release; use MAJOR.MINOR.PATCH, for example 0.11.0`}},
		{"other patch", "spliceVersion: 0.10.1\n", []string{"warning spliceVersion: 0.10.1 is selectable but not a qualification target (targets: 0.10.2, 0.10.3, 0.10.4, 0.10.6, 0.11.0; qualified: none yet)"}},
	})
}

func TestFixtures(t *testing.T) {
	for _, tc := range []struct {
		file string
		want []string
	}{
		{"camel-case.yaml", nil},
		{"hyphenated-keys.yaml", []string{"warning 4:1: spliceVersion: 0.10.4 has not passed the acceptance run yet (qualified: 0.10.2)"}},
		{"hyphenated-keys-splice-0.8.yaml", []string{"error 4:1: spliceVersion: 0.8.3 cannot be used with LocalNet config files (supported: Splice 0.9, 0.10 and 0.11; qualification targets: 0.10.2, 0.10.3, 0.10.4, 0.10.6, 0.11.0)"}},
		{"sv-synchronizers.yaml", []string{"warning 2:1: spliceVersion: 0.10.4 has not passed the acceptance run yet (qualified: 0.10.2)"}},
		{"version-string.yaml", []string{
			`warning 1:1: version: "1.0" is read as version 1; write version: 1`,
			"warning 4:3: auth.keycloak: ignored, because DevKit runs Splice LocalNet's HS256 auth",
		}},
		{"both-forms.yaml", []string{
			"error 3:1: spliceVersion: set either splice or spliceVersion, not both",
			"error 6:1: dedicated-synchronizers: set either dedicatedSynchronizers or dedicated-synchronizers, not both",
		}},
	} {
		t.Run(tc.file, func(t *testing.T) {
			f, issues, err := Load(filepath.Join("testdata", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			if !HasErrors(issues) {
				issues = append(issues, Validate(f, ValidateEnv{})...)
			}
			if got := issueLines(issues); strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("issues:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
		})
	}
}
