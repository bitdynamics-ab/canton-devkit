package render

import (
	"fmt"
	"strings"
)

type Shape struct {
	Major                 string
	AdminAPIClientConfig  bool
	CantonHealthHTTP      bool
	ParticipantIdentifier string
	BFTSequencer          bool
	ProtocolVersionFold   string
}

const foldLatestProtocolVersion = "fold(ProtocolVersion.latest)"

var shapes = []Shape{
	{Major: "0.9", ProtocolVersionFold: foldLatestProtocolVersion},
	{Major: "0.10", AdminAPIClientConfig: true, CantonHealthHTTP: true, ProtocolVersionFold: foldLatestProtocolVersion},
	{
		Major:                 "0.11",
		AdminAPIClientConfig:  true,
		CantonHealthHTTP:      true,
		ParticipantIdentifier: "participant",
		BFTSequencer:          true,
		ProtocolVersionFold:   "fold[ProtocolVersion](ProtocolVersion.v37)",
	},
}

func ShapeFor(major string) (Shape, error) {
	majors := make([]string, len(shapes))
	for i, s := range shapes {
		if s.Major == major {
			return s, nil
		}
		majors[i] = s.Major
	}
	return Shape{}, fmt.Errorf("LocalNet config files cannot be rendered for Splice %s (supported: %s)", major, strings.Join(majors, ", "))
}
