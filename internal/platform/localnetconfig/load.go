package localnetconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

func Load(path string) (*File, []Issue, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	f, issues := Parse(data)
	return f, issues, nil
}

func Parse(data []byte) (*File, []Issue) {
	d := &decoder{collector: collector{positions: map[string]Position{}}}
	documents := yaml.NewDecoder(bytes.NewReader(data))
	root, err := nextDocument(documents)
	if err != nil && !errors.Is(err, io.EOF) {
		d.issues = append(d.issues, syntaxIssue(err))
		return nil, d.issues
	}
	if root == nil || isNull(root) {
		d.errorf("", CodeSyntax, "the file is empty")
		return nil, d.issues
	}
	f := &File{positions: d.positions}
	d.decode(root, reflect.ValueOf(f).Elem(), "")
	d.rejectMoreDocuments(documents)
	return f, d.sorted()
}

func nextDocument(documents *yaml.Decoder) (*yaml.Node, error) {
	var doc yaml.Node
	if err := documents.Decode(&doc); err != nil {
		return nil, err
	}
	return doc.Content[0], nil
}

func (d *decoder) rejectMoreDocuments(documents *yaml.Decoder) {
	for {
		extra, err := nextDocument(documents)
		switch {
		case errors.Is(err, io.EOF):
			return
		case err != nil:
			d.issues = append(d.issues, syntaxIssue(err))
			return
		case !isNull(extra):
			d.errorAt(extra, "", CodeUnsupported, "a LocalNet config file holds one YAML document, and another one starts here")
			return
		}
	}
}

var (
	yamlErrorLine       = regexp.MustCompile(`^yaml: line (\d+): (.*)$`)
	zeroBasedYAMLErrors = []string{
		"did not find expected ',' or ']'",
		"did not find expected ',' or '}'",
		"did not find expected '-' indicator",
		"did not find expected <document start>",
		"did not find expected key",
		"did not find expected node content",
		"found duplicate %TAG directive",
		"found duplicate %YAML directive",
		"found incompatible YAML document",
		"found undefined tag handle",
	}
)

func syntaxIssue(err error) Issue {
	msg := err.Error()
	issue := Issue{Severity: SeverityError, Code: CodeSyntax, Message: strings.TrimPrefix(msg, "yaml: ")}
	if m := yamlErrorLine.FindStringSubmatch(msg); m != nil {
		issue.Line, _ = strconv.Atoi(m[1])
		issue.Message = m[2]
		if slices.Contains(zeroBasedYAMLErrors, issue.Message) {
			issue.Line++
		}
	}
	return issue
}

const maxNodes = 100_000

type decoder struct {
	collector
	nodes int
}

type nodeDecoder interface {
	decodeNode(d *decoder, n *yaml.Node, path string)
}

func (d *decoder) mark(path string, n *yaml.Node) {
	if _, ok := d.positions[path]; !ok {
		d.positions[path] = Position{Line: n.Line, Column: n.Column}
	}
}

func resolve(n *yaml.Node) *yaml.Node {
	for n.Kind == yaml.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	return n
}

func isNull(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null"
}

func describe(n *yaml.Node) string {
	if isNull(n) {
		return "an empty value"
	}
	switch n.Kind {
	case yaml.MappingNode:
		return "a map"
	case yaml.SequenceNode:
		return "a list"
	}
	return strconv.Quote(n.Value)
}

func (d *decoder) errorAt(n *yaml.Node, path, code, message string) {
	d.issues = append(d.issues, Issue{Path: path, Line: n.Line, Column: n.Column, Severity: SeverityError, Code: code, Message: message})
}

func (d *decoder) typeError(path string, n *yaml.Node, want string) {
	d.errorf(path, CodeType, "expected %s, got %s", want, describe(n))
}

func (d *decoder) decode(n *yaml.Node, v reflect.Value, path string) {
	if d.nodes++; d.nodes > maxNodes {
		if d.nodes == maxNodes+1 {
			d.errorf("", CodeLimit, "the file has more than %d values once YAML aliases are expanded", maxNodes)
		}
		return
	}
	n = resolve(n)
	d.mark(path, n)
	if dec, ok := v.Addr().Interface().(nodeDecoder); ok {
		dec.decodeNode(d, n, path)
		return
	}
	if isNull(n) {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		elem := reflect.New(v.Type().Elem())
		d.decode(n, elem.Elem(), path)
		v.Set(elem)
	case reflect.Struct:
		d.decodeStruct(n, v, path)
	case reflect.Slice:
		d.decodeSlice(n, v, path)
	case reflect.Map:
		d.decodeMap(n, v, path)
	case reflect.String:
		if n.Kind != yaml.ScalarNode {
			d.typeError(path, n, "a text value")
			return
		}
		v.SetString(n.Value)
	case reflect.Int:
		var i int
		if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!int" || n.Decode(&i) != nil {
			d.typeError(path, n, "a whole number")
			return
		}
		v.SetInt(int64(i))
	}
}

type entry struct {
	key, value *yaml.Node
}

func (d *decoder) entries(n *yaml.Node, path string) []entry {
	if n.Kind != yaml.MappingNode {
		d.typeError(path, n, "a map")
		return nil
	}
	seen := map[string]int{}
	var out []entry
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, val := resolve(n.Content[i]), n.Content[i+1]
		if k.ShortTag() == "!!merge" {
			d.errorAt(k, childPath(path, k.Value), CodeUnsupported, "YAML merge keys (<<) are not supported; write the keys out")
			continue
		}
		if line, dup := seen[k.Value]; dup {
			d.errorAt(k, childPath(path, k.Value), CodeDuplicateKey, fmt.Sprintf("duplicate key (first set on line %d)", line))
			continue
		}
		seen[k.Value] = k.Line
		out = append(out, entry{k, val})
	}
	return out
}

type field struct {
	index    int
	name     string
	alias    string
	required bool
}

func structFields(t reflect.Type) []field {
	var out []field
	for i := range t.NumField() {
		sf := t.Field(i)
		name := sf.Tag.Get("yaml")
		if !sf.IsExported() || name == "" || name == "-" {
			continue
		}
		out = append(out, field{index: i, name: name, alias: sf.Tag.Get("alias"), required: sf.Tag.Get("required") == "true"})
	}
	return out
}

func (d *decoder) decodeStruct(n *yaml.Node, v reflect.Value, path string) {
	if n.Kind != yaml.MappingNode {
		d.typeError(path, n, "a map")
		return
	}
	fields := structFields(v.Type())
	set := map[string]string{}
	for _, e := range d.entries(n, path) {
		key := e.key.Value
		f, ok := lookupField(fields, key)
		if !ok {
			d.errorAt(e.key, childPath(path, key), CodeUnknownKey, "unknown key"+suggestion(key, fields))
			continue
		}
		if prev, dup := set[f.name]; dup {
			d.errorAt(e.key, childPath(path, key), CodeAliasConflict, fmt.Sprintf("set either %s or %s, not both", prev, key))
			continue
		}
		set[f.name] = key
		d.mark(childPath(path, f.name), e.key)
		d.decode(e.value, v.Field(f.index), childPath(path, f.name))
		if f.required && v.Field(f.index).Kind() == reflect.String && isEmptyText(e.value) {
			d.errorf(childPath(path, f.name), CodeRequired, "must not be empty")
		}
	}
	d.requireFields(fields, set, path)
}

func isEmptyText(n *yaml.Node) bool {
	n = resolve(n)
	return n.Kind == yaml.ScalarNode && (isNull(n) || n.Value == "")
}

func (d *decoder) requireFields(fields []field, set map[string]string, path string) {
	for _, f := range fields {
		if _, ok := set[f.name]; f.required && !ok {
			d.errorf(childPath(path, f.name), CodeRequired, "required")
		}
	}
}

func lookupField(fields []field, key string) (field, bool) {
	for _, f := range fields {
		if key == f.name || (f.alias != "" && key == f.alias) {
			return f, true
		}
	}
	return field{}, false
}

func suggestion(key string, fields []field) string {
	best, bestDist := "", 3
	for _, f := range fields {
		if dist := levenshtein(strings.ToLower(key), strings.ToLower(f.name)); dist < bestDist {
			best, bestDist = f.name, dist
		}
	}
	if best == "" {
		return ""
	}
	return fmt.Sprintf(" (did you mean %q?)", best)
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}

func (d *decoder) decodeSlice(n *yaml.Node, v reflect.Value, path string) {
	if n.Kind != yaml.SequenceNode {
		d.typeError(path, n, "a list")
		return
	}
	out := reflect.MakeSlice(v.Type(), len(n.Content), len(n.Content))
	for i, item := range n.Content {
		d.decode(item, out.Index(i), itemPath(path, i))
		if elem := out.Index(i); elem.Kind() == reflect.Struct && isNull(resolve(item)) {
			d.requireFields(structFields(elem.Type()), nil, itemPath(path, i))
		}
	}
	v.Set(out)
}

func (d *decoder) decodeMap(n *yaml.Node, v reflect.Value, path string) {
	entries := d.entries(n, path)
	if n.Kind != yaml.MappingNode {
		return
	}
	out := reflect.MakeMapWithSize(v.Type(), len(entries))
	for _, e := range entries {
		p := childPath(path, e.key.Value)
		d.mark(p, e.key)
		elem := reflect.New(v.Type().Elem()).Elem()
		d.decode(e.value, elem, p)
		out.SetMapIndex(reflect.ValueOf(e.key.Value), elem)
	}
	v.Set(out)
}

func (v *FileVersion) decodeNode(d *decoder, n *yaml.Node, path string) {
	if n.Kind != yaml.ScalarNode || isNull(n) {
		d.typeError(path, n, "the number 1")
		return
	}
	var number float64
	numeric := (n.ShortTag() == "!!int" || n.ShortTag() == "!!float") && n.Decode(&number) == nil
	switch {
	case n.ShortTag() == "!!int" && n.Value == "1":
		*v = 1
	case numeric && number == 1, n.ShortTag() == "!!str" && n.Value == "1.0":
		*v = 1
		d.warnf(path, CodeVersion, "%q is read as version 1; write version: 1", n.Value)
	case n.ShortTag() == "!!str" && strings.TrimLeft(n.Value, "0") == "1":
		d.errorf(path, CodeVersion, "%q is quoted; write version: 1", n.Value)
	default:
		d.errorf(path, CodeVersion, "unsupported LocalNet config version %s; this DevKit reads version 1", n.Value)
	}
}

func (s *DedicatedSynchronizers) decodeNode(d *decoder, n *yaml.Node, path string) {
	if isNull(n) {
		return
	}
	entries := d.entries(n, path)
	if n.Kind != yaml.MappingNode {
		return
	}
	out := make(DedicatedSynchronizers, 0, len(entries))
	for _, e := range entries {
		p := childPath(path, e.key.Value)
		d.mark(p, e.key)
		sync := DedicatedSynchronizer{Name: e.key.Value}
		d.decode(e.value, reflect.ValueOf(&sync).Elem(), p)
		out = append(out, sync)
	}
	*s = out
}

func (v *Validators) decodeNode(d *decoder, n *yaml.Node, path string) {
	switch {
	case isNull(n):
	case n.Kind == yaml.ScalarNode && n.ShortTag() == "!!int" && n.Decode(&v.Count) == nil:
		v.count = true
	case n.Kind == yaml.SequenceNode:
		d.decodeSlice(n, reflect.ValueOf(&v.List).Elem(), path)
	default:
		d.typeError(path, n, "a number of validators or a list of validators")
	}
}

func (p *Packages) decodeNode(d *decoder, n *yaml.Node, path string) {
	switch {
	case isNull(n):
	case n.Kind == yaml.ScalarNode && n.ShortTag() == "!!str" && n.Value == PackagesFromProject:
		p.Project, p.set = true, true
	case n.Kind == yaml.SequenceNode:
		p.set = true
		d.decodeSlice(n, reflect.ValueOf(&p.List).Elem(), path)
	default:
		d.typeError(path, n, fmt.Sprintf("a list of packages, or %q for the Daml project DevKit runs from", PackagesFromProject))
	}
}

func (a *Decimal) decodeNode(d *decoder, n *yaml.Node, path string) {
	if isNull(n) {
		return
	}
	switch n.ShortTag() {
	case "!!int", "!!float", "!!str":
		if n.Kind == yaml.ScalarNode {
			*a = Decimal(n.Value)
			return
		}
	}
	d.typeError(path, n, "a number")
}
