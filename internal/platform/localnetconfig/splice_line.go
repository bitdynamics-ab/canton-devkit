package localnetconfig

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

type SpliceLine struct {
	Major                 string
	AdminAPIClientConfig  bool
	CantonHealthHTTP      bool
	ParticipantIdentifier string
	BFTSequencer          bool
	ProtocolVersionFold   string
}

const foldLatestProtocolVersion = "fold(ProtocolVersion.latest)"

var spliceLines = []SpliceLine{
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

func SpliceLineFor(tag string) (SpliceLine, error) {
	major := SpliceMajor(tag)
	for _, l := range spliceLines {
		if l.Major == major {
			return l, nil
		}
	}
	oldest, newest := spliceLines[0], newestSpliceLine()
	if splice.IsNewerLine(major, newest.Major) {
		return newest, nil
	}
	if splice.IsNewerLine(oldest.Major, major) {
		return oldest, nil
	}
	return SpliceLine{}, fmt.Errorf("%s cannot be used with LocalNet config files (supported: Splice %s)", tag, splice.SupportedLinesText())
}

func newestSpliceLine() SpliceLine {
	return spliceLines[len(spliceLines)-1]
}
