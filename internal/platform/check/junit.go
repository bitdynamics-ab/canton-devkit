package check

import (
	"encoding/xml"
	"io"
	"strconv"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

type junitSuites struct {
	XMLName  xml.Name     `xml:"testsuites"`
	Name     string       `xml:"name,attr"`
	Tests    int          `xml:"tests,attr"`
	Failures int          `xml:"failures,attr"`
	Errors   int          `xml:"errors,attr"`
	Skipped  int          `xml:"skipped,attr"`
	Time     string       `xml:"time,attr"`
	Suites   []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name       string          `xml:"name,attr"`
	Hostname   string          `xml:"hostname,attr"`
	Timestamp  string          `xml:"timestamp,attr"`
	Tests      int             `xml:"tests,attr"`
	Failures   int             `xml:"failures,attr"`
	Errors     int             `xml:"errors,attr"`
	Skipped    int             `xml:"skipped,attr"`
	Time       string          `xml:"time,attr"`
	Properties []junitProperty `xml:"properties>property,omitempty"`
	Cases      []junitCase     `xml:"testcase"`
	ms         int64
}

type junitProperty struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type junitCase struct {
	Classname string        `xml:"classname,attr"`
	Name      string        `xml:"name,attr"`
	Time      string        `xml:"time,attr"`
	Failure   *junitFailure `xml:"failure,omitempty"`
	Skipped   *junitSkipped `xml:"skipped,omitempty"`
	SystemOut *junitText    `xml:"system-out,omitempty"`
}

type junitText struct {
	Text string `xml:",cdata"`
}

type junitFailure struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Body    string `xml:",cdata"`
}

type junitSkipped struct {
	Message string `xml:"message,attr"`
}

func seconds(ms int64) string {
	return strconv.FormatFloat(float64(ms)/1000, 'f', 3, 64)
}

func WriteJUnit(w io.Writer, r types.CheckReport, o Output) error {
	var props []junitProperty
	for _, p := range [][2]string{{"splice_version", r.SpliceVersion}, {"devkit_version", r.DevKitVersion}, {"fingerprint", r.Fingerprint}} {
		if p[1] != "" {
			props = append(props, junitProperty{Name: p[0], Value: p[1]})
		}
	}
	doc := junitSuites{Name: o.Title, Time: seconds(r.DurationMS)}
	index := map[string]int{}
	for _, res := range r.Results {
		suite := res.Suite
		if suite == "" {
			suite = "checks"
		}
		i, ok := index[suite]
		if !ok {
			i = len(doc.Suites)
			index[suite] = i
			doc.Suites = append(doc.Suites, junitSuite{Name: suite, Hostname: r.Target.Name, Timestamp: r.StartedAt, Properties: props})
		}
		s := &doc.Suites[i]
		c := junitCase{Classname: "localnet." + r.Target.Name + "." + suite, Name: res.ID, Time: seconds(res.DurationMS)}
		body := strings.Join(explanation(res), "\n")
		switch {
		case failing(res, o.Strict):
			c.Failure = &junitFailure{Message: res.Message, Type: res.ID, Body: body}
			s.Failures++
		case res.Status == types.CheckSkip:
			c.Skipped = &junitSkipped{Message: res.Message}
			s.Skipped++
		case res.Status == types.CheckWarn:
			c.SystemOut = &junitText{Text: strings.TrimSpace("WARN: " + res.Message + "\n" + body)}
		}
		s.Tests++
		s.ms += res.DurationMS
		s.Cases = append(s.Cases, c)
	}
	for i := range doc.Suites {
		s := &doc.Suites[i]
		s.Time = seconds(s.ms)
		doc.Tests += s.Tests
		doc.Failures += s.Failures
		doc.Skipped += s.Skipped
	}
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n")
	return err
}
