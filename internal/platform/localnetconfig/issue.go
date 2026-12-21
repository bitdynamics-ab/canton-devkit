package localnetconfig

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
)

const (
	CodeSyntax           = "syntax"
	CodeType             = "type"
	CodeUnknownKey       = "unknown_key"
	CodeDuplicateKey     = "duplicate_key"
	CodeAliasConflict    = "alias_conflict"
	CodeRequired         = "required"
	CodeVersion          = "version"
	CodeInvalid          = "invalid"
	CodeReserved         = "reserved"
	CodeDuplicate        = "duplicate"
	CodeUnknownReference = "unknown_reference"
	CodeLimit            = "limit"
	CodeUnsupported      = "unsupported"
	CodeUnqualified      = "unqualified"
	CodeIgnored          = "ignored"
	CodeNotFound         = "not_found"
	CodeUnused           = "unused"
	CodeInstance         = "instance"
	CodeRemote           = "remote"
)

type Position struct {
	Line   int
	Column int
}

type Issue struct {
	Path     string
	Line     int
	Column   int
	Severity Severity
	Code     string
	Message  string
}

func (i Issue) String() string {
	var b strings.Builder
	if i.Line > 0 {
		fmt.Fprintf(&b, "%d:%d: ", i.Line, i.Column)
	}
	if i.Path != "" {
		b.WriteString(i.Path + ": ")
	}
	b.WriteString(i.Message)
	return b.String()
}

func HasErrors(issues []Issue) bool {
	return slices.ContainsFunc(issues, func(i Issue) bool { return i.Severity == SeverityError })
}

type collector struct {
	positions map[string]Position
	issues    []Issue
}

func (c *collector) add(severity Severity, path, code, message string) {
	p := c.locate(path)
	c.issues = append(c.issues, Issue{Path: path, Line: p.Line, Column: p.Column, Severity: severity, Code: code, Message: message})
}

func (c *collector) errorf(path, code, format string, args ...any) {
	c.add(SeverityError, path, code, fmt.Sprintf(format, args...))
}

func (c *collector) warnf(path, code, format string, args ...any) {
	c.add(SeverityWarning, path, code, fmt.Sprintf(format, args...))
}

func (c *collector) sorted() []Issue {
	return SortIssues(c.issues)
}

func SortIssues(issues []Issue) []Issue {
	slices.SortStableFunc(issues, func(a, b Issue) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column))
	})
	return issues
}

func (c *collector) locate(path string) Position {
	for {
		if p, ok := c.positions[path]; ok {
			return p
		}
		if path == "" {
			return Position{}
		}
		path = parentPath(path)
	}
}

func parentPath(path string) string {
	cut := max(strings.LastIndexByte(path, '.'), strings.LastIndexByte(path, '['))
	if cut < 0 {
		return ""
	}
	return path[:cut]
}

func childPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func itemPath(path string, i int) string {
	return fmt.Sprintf("%s[%d]", path, i)
}
