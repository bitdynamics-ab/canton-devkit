package participantflag

import (
	"fmt"

	"github.com/spf13/pflag"
)

const Name = "participant"

var Aliases = []string{"role", "validator"}

type choice struct {
	target *string
	from   string
}

type value struct {
	choice *choice
	flag   string
}

func (v value) String() string {
	if v.choice == nil || v.choice.target == nil {
		return ""
	}
	return *v.choice.target
}

func (value) Type() string { return "string" }

func (v value) Set(s string) error {
	c := v.choice
	if c.from != "" && c.from != v.flag && *c.target != s {
		return fmt.Errorf("conflicts with --%s %q", c.from, *c.target)
	}
	*c.target = s
	c.from = v.flag
	return nil
}

func Var(fs *pflag.FlagSet, target *string, def, usage string) {
	*target = def
	c := &choice{target: target}
	fs.Var(value{choice: c, flag: Name}, Name, usage)
	for _, alias := range Aliases {
		fs.Var(value{choice: c, flag: alias}, alias, "Alias for --"+Name+".")
		_ = fs.MarkHidden(alias)
	}
}
