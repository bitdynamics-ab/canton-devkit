package harness

import (
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
)

type Surface struct {
	items    []string
	commands map[string]string
	routes   *http.ServeMux
}

func LoadSurface(path string) (*Surface, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseSurface(string(data))
}

func ParseSurface(manifest string) (*Surface, error) {
	type command struct {
		path   string
		flags  bool
		hidden bool
	}
	s := &Surface{commands: map[string]string{}, routes: http.NewServeMux()}
	var commands []command
	section := ""
	for line := range strings.Lines(manifest) {
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "["):
			section = line
		case section == "[CLI]" && strings.HasPrefix(line, "  flags:"):
			if len(commands) == 0 {
				return nil, fmt.Errorf("flags line %q has no command", line)
			}
			commands[len(commands)-1].flags = true
		case section == "[CLI]":
			path, hidden := strings.CutSuffix(line, " (hidden)")
			path, aliases, _ := strings.Cut(path, " [aliases: ")
			commands = append(commands, command{path: path, hidden: hidden})
			s.commands[path] = path
			parent := path[:max(strings.LastIndex(path, " "), 0)]
			for alias := range strings.SplitSeq(strings.TrimSuffix(aliases, "]"), ", ") {
				if alias != "" {
					s.commands[parent+" "+alias] = path
				}
			}
		case section == "[HTTP]":
			s.routes.HandleFunc(line, func(http.ResponseWriter, *http.Request) {})
			if strings.Contains(line, " ") {
				s.items = append(s.items, line)
			}
		}
	}
	for _, c := range commands {
		group := slices.ContainsFunc(commands, func(other command) bool {
			return strings.HasPrefix(other.path, c.path+" ")
		})
		if !c.hidden && strings.Contains(c.path, " ") && (c.flags || !group) {
			s.items = append(s.items, c.path)
		}
	}
	if len(s.items) == 0 {
		return nil, fmt.Errorf("manifest lists no commands or routes")
	}
	slices.Sort(s.items)
	return s, nil
}

func (s *Surface) Items() []string { return slices.Clone(s.items) }

func (s *Surface) Command(args []string) (string, error) {
	match, prefix := "", "canton-devkit"
	for _, arg := range args {
		prefix += " " + arg
		path, ok := s.commands[prefix]
		if !ok {
			break
		}
		match, prefix = path, path
	}
	if match == "" {
		return "", fmt.Errorf("command %q is not in SURFACE.txt", strings.Join(args, " "))
	}
	return match, nil
}

func (s *Surface) Route(r *http.Request) (string, error) {
	_, pattern := s.routes.Handler(r)
	if !strings.Contains(pattern, " ") {
		return "", fmt.Errorf("route %s %s is not in SURFACE.txt", r.Method, r.URL.Path)
	}
	return pattern, nil
}
