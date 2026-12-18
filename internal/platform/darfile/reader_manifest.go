package darfile

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

type Manifest struct {
	ManifestVersion string
	CreatedBy       string
	Name            string
	SdkVersion      string
	MainDalf        string
	Dalfs           []string
	Format          string
	Encryption      string
}

const maxManifestLogicalLines = 100_000

func parseManifest(r io.Reader) (*Manifest, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var logical []string
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			break
		}
		if strings.HasPrefix(line, " ") && len(logical) > 0 {
			logical[len(logical)-1] += line[1:]
			continue
		}
		if len(logical) >= maxManifestLogicalLines {
			return nil, fmt.Errorf("manifest has more than %d header lines (possible malicious input)", maxManifestLogicalLines)
		}
		logical = append(logical, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}

	m := &Manifest{}
	for _, line := range logical {
		colon := strings.IndexByte(line, ':')
		if colon < 0 {
			continue
		}
		key := strings.TrimSpace(line[:colon])
		val := strings.TrimSpace(line[colon+1:])
		switch key {
		case "Manifest-Version":
			m.ManifestVersion = val
		case "Created-By":
			m.CreatedBy = val
		case "Name":
			m.Name = val
		case "Sdk-Version":
			m.SdkVersion = val
		case "Main-Dalf":
			m.MainDalf = val
		case "Dalfs":
			for _, p := range strings.Split(val, ",") {
				if p = strings.TrimSpace(p); p != "" {
					m.Dalfs = append(m.Dalfs, p)
				}
			}
		case "Format":
			m.Format = val
		case "Encryption":
			m.Encryption = val
		}
	}

	if m.Name == "" || m.MainDalf == "" {
		return nil, fmt.Errorf("manifest missing required Name/Main-Dalf headers")
	}
	if len(m.Dalfs) == 0 {
		m.Dalfs = []string{m.MainDalf}
	}
	return m, nil
}
