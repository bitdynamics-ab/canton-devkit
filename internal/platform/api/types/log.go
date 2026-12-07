package types

import "time"

type LogLine struct {
	Time    string `json:"time,omitempty"`
	Service string `json:"service"`
	Level   string `json:"level,omitempty"`
	Message string `json:"message"`
}

func (l LogLine) ParsedTime() (time.Time, bool) {
	if l.Time == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, l.Time)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}
