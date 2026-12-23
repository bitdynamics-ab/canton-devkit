package ghworkflow

import "testing"

func TestEscape(t *testing.T) {
	if got := Data("50% done\r\nnext: a,b"); got != "50%25 done%0D%0Anext: a,b" {
		t.Errorf("Data = %q", got)
	}
	if got := Property("check: a,b\n100%"); got != "check%3A a%2Cb%0A100%25" {
		t.Errorf("Property = %q", got)
	}
}
