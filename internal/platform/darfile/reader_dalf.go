package darfile

import (
	"fmt"
	"path"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
)

type PackageMeta struct {
	PackageID string
	Name      string
	Version   string
	LFMajor   string
	LFMinor   string
	SizeBytes int64
	SHA256    string
	IsMain    bool

	Contents *PackageContents `json:"contents,omitempty"`
}

func (p *PackageMeta) LFVersion() string {
	if p.LFMajor == "" {
		return "?"
	}
	if p.LFMinor == "" {
		return p.LFMajor
	}
	return p.LFMajor + "." + p.LFMinor
}

func parseDalfFilename(p string) (name, version, hash string) {
	base := path.Base(p)
	base = strings.TrimSuffix(base, ".dalf")

	if i := strings.LastIndexByte(base, '-'); i >= 0 {
		candidate := base[i+1:]
		if len(candidate) == 64 && isHex(candidate) {
			hash = candidate
			base = base[:i]
		}
	}

	if i := strings.LastIndexByte(base, '-'); i >= 0 {
		candidate := base[i+1:]
		if len(candidate) > 0 && candidate[0] >= '0' && candidate[0] <= '9' {
			version = candidate
			base = base[:i]
		}
	}
	name = base
	return
}

func isHex(s string) bool {
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

const (
	archiveFieldHashFn  = 1
	archiveFieldPayload = 3
	archiveFieldHash    = 4
)

const (
	payloadFieldDamlLf1 = 1
	payloadFieldMinor   = 3
	payloadFieldDamlLf2 = 4
)

func decodeArchiveEnvelope(data []byte) (packageID, lfMajor, lfMinor string, err error) {
	var payload []byte
	for len(data) > 0 {
		num, typ, n := protowire.ConsumeTag(data)
		if n < 0 {
			return "", "", "", fmt.Errorf("tag: %w", protowire.ParseError(n))
		}
		data = data[n:]

		switch int(num) {
		case archiveFieldHash:
			v, n2 := protowire.ConsumeString(data)
			if n2 < 0 {
				return "", "", "", fmt.Errorf("hash field: %w", protowire.ParseError(n2))
			}
			packageID = v
			data = data[n2:]
		case archiveFieldPayload:
			v, n2 := protowire.ConsumeBytes(data)
			if n2 < 0 {
				return "", "", "", fmt.Errorf("payload field: %w", protowire.ParseError(n2))
			}
			payload = append(payload[:0], v...)
			data = data[n2:]
		default:
			n2 := protowire.ConsumeFieldValue(num, typ, data)
			if n2 < 0 {
				return "", "", "", fmt.Errorf("skip field %d: %w", num, protowire.ParseError(n2))
			}
			data = data[n2:]
		}
	}

	if len(payload) == 0 {
		return packageID, "", "", nil
	}

	for len(payload) > 0 {
		num, typ, n := protowire.ConsumeTag(payload)
		if n < 0 {
			return packageID, "", "", fmt.Errorf("payload tag: %w", protowire.ParseError(n))
		}
		payload = payload[n:]
		switch int(num) {
		case payloadFieldDamlLf1:
			lfMajor = "1"
			n2 := protowire.ConsumeFieldValue(num, typ, payload)
			if n2 < 0 {
				return packageID, lfMajor, "", fmt.Errorf("skip lf1: %w", protowire.ParseError(n2))
			}
			payload = payload[n2:]
		case payloadFieldDamlLf2:
			lfMajor = "2"
			n2 := protowire.ConsumeFieldValue(num, typ, payload)
			if n2 < 0 {
				return packageID, lfMajor, "", fmt.Errorf("skip lf2: %w", protowire.ParseError(n2))
			}
			payload = payload[n2:]
		case payloadFieldMinor:
			v, n2 := protowire.ConsumeString(payload)
			if n2 < 0 {
				return packageID, lfMajor, "", fmt.Errorf("minor: %w", protowire.ParseError(n2))
			}
			lfMinor = v
			payload = payload[n2:]
		default:
			n2 := protowire.ConsumeFieldValue(num, typ, payload)
			if n2 < 0 {
				return packageID, lfMajor, "", fmt.Errorf("skip payload field %d: %w", num, protowire.ParseError(n2))
			}
			payload = payload[n2:]
		}
	}

	return packageID, lfMajor, lfMinor, nil
}
