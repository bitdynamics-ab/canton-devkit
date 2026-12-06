package tunnel

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
)

const (
	ClassGateway        = "gateway"
	ClassUI             = "ui"
	ClassLedger         = "ledger"
	ClassJSONLedger     = "json-ledger"
	ClassAdmin          = "admin"
	ClassValidatorAdmin = "validator-admin"
	ClassMetrics        = "metrics"
	ClassDatabase       = "database"
	ClassOther          = "other"

	Placeholder = "<user>@<host>"
)

var classOrder = []string{ClassGateway, ClassUI, ClassLedger, ClassJSONLedger, ClassAdmin, ClassValidatorAdmin, ClassMetrics, ClassDatabase, ClassOther}

var gatewayKeys = []string{"app_user_ui", "app_provider_ui", "sv_ui"}

var prefixes = []struct{ prefix, class string }{
	{"participant_ledger_", ClassLedger},
	{"participant_json_", ClassJSONLedger},
	{"participant_admin_", ClassAdmin},
	{"validator_admin_", ClassValidatorAdmin},
}

func Classify(key string) (class string, required bool) {
	if slices.Contains(gatewayKeys, key) {
		return ClassGateway, true
	}
	for _, p := range prefixes {
		if strings.HasPrefix(key, p.prefix) {
			return p.class, false
		}
	}
	switch {
	case key == "postgres":
		return ClassDatabase, false
	case strings.HasSuffix(key, "_metrics"):
		return ClassMetrics, false
	case strings.HasSuffix(key, "_ui"):
		return ClassUI, false
	}
	return ClassOther, false
}

func Plan(ports map[string]int) []types.TunnelForward {
	forwards := make([]types.TunnelForward, 0, len(ports))
	for key, port := range ports {
		if port <= 0 {
			continue
		}
		class, required := Classify(key)
		forwards = append(forwards, types.TunnelForward{Key: key, Class: class, LocalPort: port, RemotePort: port, Required: required})
	}
	slices.SortFunc(forwards, func(a, b types.TunnelForward) int {
		if d := slices.Index(classOrder, a.Class) - slices.Index(classOrder, b.Class); d != 0 {
			return d
		}
		return strings.Compare(a.Key, b.Key)
	})
	return forwards
}

type Target struct {
	Destination  string
	Port         int
	IdentityFile string
}

var destinationPattern = regexp.MustCompile(`^([A-Za-z0-9._-]+@)?[A-Za-z0-9.:\[\]_-]+$`)

func (t Target) Validate() error {
	switch {
	case t.Destination != "" && (strings.HasPrefix(t.Destination, "-") || !destinationPattern.MatchString(t.Destination)):
		return fmt.Errorf("SSH destination %q is not [user@]host", t.Destination)
	case t.Port < 0 || t.Port > 65535:
		return fmt.Errorf("SSH port %d is not between 1 and 65535", t.Port)
	case strings.ContainsAny(t.IdentityFile, "\x00\n\r"):
		return errors.New("the identity file path contains a control character")
	case strings.HasPrefix(t.IdentityFile, "-"):
		return fmt.Errorf("identity file %q starts with a dash", t.IdentityFile)
	}
	return nil
}

func Command(t Target, forwards []types.TunnelForward) []string {
	args := []string{"ssh", "-N", "-o", "ExitOnForwardFailure=yes"}
	for _, f := range forwards {
		args = append(args, "-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", f.LocalPort, f.RemotePort))
	}
	if t.Port != 0 && t.Port != 22 {
		args = append(args, "-p", strconv.Itoa(t.Port))
	}
	if t.IdentityFile != "" {
		args = append(args, "-i", t.IdentityFile)
	}
	return append(args, cmp.Or(t.Destination, Placeholder))
}

var safeWord = regexp.MustCompile(`^~?[A-Za-z0-9@%+=:,./_\[\]-]+$`)

func Quote(arg string) string {
	if arg == Placeholder || safeWord.MatchString(arg) {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

func Line(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = Quote(a)
	}
	return strings.Join(quoted, " ")
}

func Lines(args []string) string {
	var b strings.Builder
	for i := 0; i < len(args); i++ {
		switch {
		case i == 0:
			b.WriteString(Quote(args[i]))
		case args[i] == "-L" || args[i] == "-o" || args[i] == "-p" || args[i] == "-i":
			b.WriteString(" \\\n  " + Quote(args[i]) + " " + Quote(args[i+1]))
			i++
		case i == len(args)-1:
			b.WriteString(" \\\n  " + Quote(args[i]))
		default:
			b.WriteString(" " + Quote(args[i]))
		}
	}
	return b.String()
}
