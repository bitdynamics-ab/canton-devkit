package localnetconfig

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func changeLines(c types.LocalNetConfigChanges) []string {
	var out []string
	for _, it := range c.Items {
		out = append(out, fmt.Sprintf("%s %s %q->%q %s", it.Class, it.Path, it.Before, it.After, it.Reason))
	}
	return out
}

const diffBase = `version: 1
spliceVersion: 0.10.2
dedicatedSynchronizers: {s1: {}, s2: {}}
validators:
  - name: a
    synchronizers: [{name: s1}, {name: s2, priority: 1}]
    parties: [{hint: p, amulets: 10}, {hint: q, amulets: 5}]
    users:
      - {id: u, primaryParty: p, rights: [CanReadAsAnyParty], parties: [{hint: p}, {hint: q, rights: [CanReadAs]}]}
      - {id: gone}
  - name: b
packages:
  - {dar: one.dar, uploadTo: [a, b], vet: {s1: [a]}}
  - {dar: two.dar}
`

func TestDiffClassifiesEachChange(t *testing.T) {
	prev := planOK(t, diffBase, PlanInput{Instance: "x"})
	for _, tc := range []struct {
		name  string
		edits []string
		class string
		want  []string
	}{
		{"same file", nil, ChangeNone, nil},
		{"splice version", []string{"spliceVersion: 0.10.2", "spliceVersion: 0.10.4"}, ChangeRecreate, []string{`recreate spliceVersion "0.10.2"->"0.10.4" changes the Splice version`}},
		{"base port", []string{"spliceVersion: 0.10.2", "spliceVersion: 0.10.2\nbasePort: 6000"}, ChangeRecreate, []string{`recreate basePort "0"->"6000" moves the published ports`}},
		{"add validator", []string{"  - name: b\n", "  - name: b\n  - name: c\n"}, ChangeRestart, []string{
			`restart validators.c ""->"c" adds validator c`,
			`provision packages.two.uploadTo ""->"c" uploads to c`,
			`provision packages.two.vet.global ""->"c" vets two for c on global`,
		}},
		{"remove validator", []string{"  - name: b\n", "", "uploadTo: [a, b]", "uploadTo: [a]"}, ChangeRecreate, []string{
			`recreate validators.b "b"->"" removes validator b`,
			`recreate packages.one.uploadTo "b"->"" stops uploading to b`,
			`recreate packages.two.uploadTo "b"->"" stops uploading to b`,
			`recreate packages.one.vet.global "b"->"" unvets one for b on global`,
			`recreate packages.two.vet.global "b"->"" unvets two for b on global`,
		}},
		{"connection and priority", []string{"[{name: s1}, {name: s2, priority: 1}]", "[{name: s2, priority: 2}]", "vet: {s1: [a]}", "vet: {s2: [a]}"}, ChangeRecreate, []string{
			`recreate validators.a.synchronizers.s1 "s1"->"" disconnects a from s1`,
			`restart validators.a.synchronizers.s2.priority "1"->"2" changes a connection priority`,
			`recreate packages.one.vet.s1 "a"->"" unvets one for a on s1`,
			`recreate packages.two.vet.s1 "a"->"" unvets two for a on s1`,
		}},
		{"remove synchronizer", []string{"{s1: {}, s2: {}}", "{s1: {}}", "[{name: s1}, {name: s2, priority: 1}]", "[{name: s1}]"}, ChangeRecreate, []string{
			`recreate validators.a.synchronizers.s2 "s2"->"" disconnects a from s2`,
			`recreate dedicatedSynchronizers.s2 "s2"->"" removes synchronizer s2`,
			`recreate packages.one.vet.s2 "a"->"" unvets one for a on s2`,
			`recreate packages.two.vet.s2 "a"->"" unvets two for a on s2`,
		}},
		{"connect", []string{"  - name: b\n", "  - name: b\n    synchronizers: [{name: s1}]\n"}, ChangeRestart, []string{
			`restart validators.b.synchronizers.s1 ""->"s1" connects b to s1`,
			`provision packages.two.vet.s1 ""->"b" vets two for b on s1`,
		}},
		{"synchronizers", []string{"{s1: {}, s2: {}}", "{s1: {alias: one}, s2: {}, s3: {}}"}, ChangeRecreate, []string{
			`recreate dedicatedSynchronizers.s1.alias "s1"->"one" renames the synchronizer alias`,
			`restart dedicatedSynchronizers.s3 ""->"s3" adds synchronizer s3`,
		}},
		{"amulets", []string{"{hint: p, amulets: 10}, {hint: q, amulets: 5}", "{hint: p, amulets: 20}, {hint: q, amulets: 1}, {hint: r}"}, ChangeRecreate, []string{
			`provision validators.a.parties.p.amulets "10"->"20" raises the Amulet balance`,
			`recreate validators.a.parties.q.amulets "5"->"1" lowers the Amulet balance`,
			`provision validators.a.parties.r ""->"r" adds party r`,
		}},
		{"remove party", []string{"{hint: p, amulets: 10}, {hint: q, amulets: 5}", "{hint: p, amulets: 10}"}, ChangeRecreate, []string{`recreate validators.a.parties.q "q"->"" removes party q`}},
		{"users", []string{"primaryParty: p, rights: [CanReadAsAnyParty], parties: [{hint: p}, {hint: q, rights: [CanReadAs]}]}\n      - {id: gone}", "primaryParty: q, rights: [ParticipantAdmin], parties: [{hint: q, rights: [CanActAs]}, {hint: r}]}\n      - {id: new}"}, ChangeRecreate, []string{
			`recreate validators.a.users.gone "gone"->"" removes user gone`,
			`none validators.a.users.u.primaryParty "p"->"q" keeps the existing primary party`,
			`none validators.a.users.u.rights "CanReadAsAnyParty"->"" no longer declares CanReadAsAnyParty; the existing grant stays`,
			`provision validators.a.users.u.rights ""->"ParticipantAdmin" grants ParticipantAdmin`,
			`none validators.a.users.u.parties.p "p"->"" no longer declares rights on p; the existing grants stay`,
			`none validators.a.users.u.parties.q.rights "CanReadAs"->"" no longer declares CanReadAs; the existing grant stays`,
			`provision validators.a.users.u.parties.q.rights ""->"CanActAs" grants CanActAs`,
			`provision validators.a.users.u.parties.r ""->"r" gives the user rights on r`,
			`provision validators.a.users.new ""->"new" adds user new`,
		}},
		{"packages", []string{"  - {dar: two.dar}\n", "  - {dar: lib/two.dar}\n  - {dar: three.dar}\n"}, ChangeProvision, []string{
			`provision packages.two.path "two.dar"->"lib/two.dar" uploads the package from a new path`,
			`provision packages.three ""->"three" adds package three`,
		}},
		{"remove package and upload target", []string{"  - {dar: one.dar, uploadTo: [a, b], vet: {s1: [a]}}\n  - {dar: two.dar}\n", "  - {dar: one.dar, uploadTo: [a, sv], vet: {s1: [a]}}\n"}, ChangeRecreate, []string{
			`recreate packages.two "two"->"" removes package two, which unvets it`,
			`recreate packages.one.uploadTo "b"->"" stops uploading to b`,
			`provision packages.one.uploadTo ""->"sv" uploads to sv`,
			`recreate packages.one.vet.global "b"->"" unvets one for b on global`,
			`provision packages.one.vet.global ""->"sv" vets one for sv on global`,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := diffBase
			for i := 0; i+1 < len(tc.edits); i += 2 {
				if !strings.Contains(src, tc.edits[i]) {
					t.Fatalf("edit %q does not apply", tc.edits[i])
				}
				src = strings.Replace(src, tc.edits[i], tc.edits[i+1], 1)
			}
			got := Diff("x", BasisInferred, prev, planOK(t, src, PlanInput{Instance: "x", Prior: prev}))
			if got.Class != tc.class || got.Instance != "x" || strings.Join(changeLines(got), "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("class %s, changes:\n  %s\nwant %s:\n  %s", got.Class, strings.Join(changeLines(got), "\n  "), tc.class, strings.Join(tc.want, "\n  "))
			}
		})
	}
}

func TestDiffKeepsWhatApplyDoesNotTakeAway(t *testing.T) {
	prev := planOK(t, diffBase, PlanInput{Instance: "x"})
	src := strings.Replace(diffBase, "primaryParty: p, rights: [CanReadAsAnyParty], parties: [{hint: p}, {hint: q, rights: [CanReadAs]}]", "primaryParty: q", 1)
	got := Diff("x", BasisSaved, prev, planOK(t, src, PlanInput{Instance: "x", Prior: prev}))
	if got.Class != ChangeNone || got.Basis != BasisSaved || len(got.Items) != 4 {
		t.Errorf("class %s, basis %s, changes:\n  %s", got.Class, got.Basis, strings.Join(changeLines(got), "\n  "))
	}
}

func TestDiffAgainstTheSV(t *testing.T) {
	prev := planOK(t, "version: 1\ndedicatedSynchronizers: {app-synchronizer: {}}\n", PlanInput{})
	next := planOK(t, "version: 1\ndedicatedSynchronizers: {app-synchronizer: {}}\nsv: {synchronizers: [{name: app-synchronizer}]}\n", PlanInput{Prior: prev})
	if got := changeLines(Diff("", BasisInferred, prev, next)); len(got) != 1 || got[0] != `restart sv.synchronizers.app-synchronizer ""->"app-synchronizer" connects sv to app-synchronizer` {
		t.Errorf("changes = %v", got)
	}
	if got := amount("not a number"); got.Sign() != 0 {
		t.Errorf("amount = %v", got)
	}
}

func TestDiffUnfinishedCountsTheNetworkOfEveryUpThatDidNotFinish(t *testing.T) {
	const applied = "version: 1\ndedicatedSynchronizers: {s1: {}}\nvalidators: [{name: a, synchronizers: [{name: s1}]}]\n"
	const tried = "version: 1\ndedicatedSynchronizers: {s1: {}, s2: {}}\nvalidators: [{name: a, synchronizers: [{name: s1, priority: 5}, {name: s2}], parties: [{hint: typo}]}, {name: b}]\n"
	prev := planOK(t, applied, PlanInput{})
	unfinished := []*types.LocalNetConfigPlan{planOK(t, tried, PlanInput{Prior: prev})}
	for _, tc := range []struct {
		name, src, class string
		want             []string
	}{
		{"the same file again", tried, ChangeRestart, []string{
			`restart validators.a.synchronizers.s1.priority "0"->"5" changes a connection priority`,
			`restart validators.a.synchronizers.s2 ""->"s2" connects a to s2`,
			`restart validators.b ""->"b" adds validator b`,
			`restart dedicatedSynchronizers.s2 ""->"s2" adds synchronizer s2`,
			`provision validators.a.parties.typo ""->"typo" adds party typo`,
		}},
		{"the applied file", applied, ChangeRecreate, []string{
			`recreate validators.b "b"->"" removes validator b, which an up that did not finish declared`,
			`recreate validators.a.synchronizers.s2 "s2"->"" disconnects a from s2, which an up that did not finish declared`,
			`restart validators.a.synchronizers.s1.priority "5"->"0" changes a connection priority, which an up that did not finish declared`,
			`recreate dedicatedSynchronizers.s2 "s2"->"" removes synchronizer s2, which an up that did not finish declared`,
		}},
		{"another party", strings.Replace(tried, "typo", "alice", 1), ChangeRestart, []string{
			`restart validators.a.synchronizers.s1.priority "0"->"5" changes a connection priority`,
			`restart validators.a.synchronizers.s2 ""->"s2" connects a to s2`,
			`restart validators.b ""->"b" adds validator b`,
			`restart dedicatedSynchronizers.s2 ""->"s2" adds synchronizer s2`,
			`provision validators.a.parties.alice ""->"alice" adds party alice`,
		}},
		{"another connection and validator", strings.Replace(tried, "{name: b}", "{name: b, synchronizers: [{name: s2}]}, {name: c}", 1), ChangeRestart, []string{
			`restart validators.a.synchronizers.s1.priority "0"->"5" changes a connection priority`,
			`restart validators.a.synchronizers.s2 ""->"s2" connects a to s2`,
			`restart validators.b ""->"b" adds validator b`,
			`restart validators.c ""->"c" adds validator c`,
			`restart dedicatedSynchronizers.s2 ""->"s2" adds synchronizer s2`,
			`provision validators.a.parties.typo ""->"typo" adds party typo`,
			`restart validators.b.synchronizers.s2 ""->"s2" connects b to s2`,
		}},
	} {
		got := DiffUnfinished("x", BasisSaved, prev, unfinished, planOK(t, tc.src, PlanInput{Prior: prev, Unfinished: unfinished}))
		if got.Class != tc.class || strings.Join(changeLines(got), "\n") != strings.Join(tc.want, "\n") {
			t.Errorf("%s: class %s, changes:\n  %s\nwant %s:\n  %s", tc.name, got.Class, strings.Join(changeLines(got), "\n  "), tc.class, strings.Join(tc.want, "\n  "))
		}
	}
	if got := DiffUnfinished("x", BasisSaved, prev, nil, prev); got.Class != ChangeNone || got.Items == nil {
		t.Errorf("without an unfinished up: %+v", got)
	}
}

func TestChangesOfAFirstUpThatDidNotFinishAreThoseItsDatabasesRuleOut(t *testing.T) {
	const tried = "version: 1\nspliceVersion: 0.10.2\ndedicatedSynchronizers: {s1: {}}\nvalidators: [{name: a, synchronizers: [{name: s1}]}, {name: b}]\n"
	unfinished := []*types.LocalNetConfigPlan{planOK(t, tried, PlanInput{})}
	for _, tc := range []struct{ name, was, is, want string }{
		{"the same file", "", "", ""},
		{"an added validator", "{name: b}", "{name: b}, {name: c}", ""},
		{"an added connection", "{name: b}", "{name: b, synchronizers: [{name: s1}]}", ""},
		{"an added synchronizer", "{s1: {}}", "{s1: {}, s2: {}}", ""},
		{"another priority", "{name: s1}]", "{name: s1, priority: 5}]", ""},
		{"a renamed validator", "{name: b}", "{name: c}", `recreate validators.b "b"->"" removes validator b, which an up that did not finish declared`},
		{"another Splice version", "0.10.2", "0.10.4", `recreate spliceVersion "0.10.2"->"0.10.4" changes the Splice version, which an up that did not finish declared`},
	} {
		next := planOK(t, strings.Replace(tried, tc.was, tc.is, 1), PlanInput{Unfinished: unfinished})
		var got []string
		if c := Changes("x", "", nil, unfinished, next); c != nil {
			got = changeLines(*c)
			if c.Class != ChangeRecreate || c.Basis != BasisSaved {
				t.Errorf("%s: class %s, basis %s", tc.name, c.Class, c.Basis)
			}
		}
		if strings.Join(got, "\n") != tc.want {
			t.Errorf("%s: changes %q, want %q", tc.name, got, tc.want)
		}
	}
}
