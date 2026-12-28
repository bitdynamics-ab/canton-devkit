package localnetconfig

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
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
	if newest := newestSpliceLine(); isNewerLine(major, newest.Major) {
		return newest, nil
	}
	return SpliceLine{}, fmt.Errorf("%s cannot be used with LocalNet config files (supported: Splice %s)", tag, supportedLines())
}

func newestSpliceLine() SpliceLine {
	return spliceLines[len(spliceLines)-1]
}

func isNewerLine(major, than string) bool {
	a, errA := lineNumbers(major)
	b, errB := lineNumbers(than)
	return errA == nil && errB == nil && slices.Compare(a, b) > 0
}

func lineNumbers(major string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(major, ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

func supportedLines() string {
	majors := make([]string, len(spliceLines))
	for i, l := range spliceLines {
		majors[i] = l.Major
	}
	last := len(majors) - 1
	return strings.Join(majors[:last], ", ") + " and " + majors[last]
}
