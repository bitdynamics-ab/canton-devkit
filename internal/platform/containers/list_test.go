package containers

import "testing"

func TestParseListRejectsIncompleteSnapshots(t *testing.T) {
	const row = `{"Service":"canton","State":"running"}`
	for _, bad := range []string{"invalid", "null", "[{}]", "[" + row + ",{}]", row + "\ninvalid", row + "\n{}"} {
		if got, err := parseList([]byte(bad)); err == nil || len(got) != 0 {
			t.Errorf("accepted %q: %+v, %v", bad, got, err)
		}
	}
	for data, want := range map[string]int{"": 0, "[]": 0, "[" + row + "]": 1, row + "\n" + row: 2} {
		got, err := parseList([]byte(data))
		if err != nil || len(got) != want {
			t.Errorf("parse %q: %+v, %v", data, got, err)
		}
	}
}
