package ghworkflow

import "strings"

var dataEscaper = strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A")

var propertyEscaper = strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A", ":", "%3A", ",", "%2C")

func Data(s string) string { return dataEscaper.Replace(s) }

func Property(s string) string { return propertyEscaper.Replace(s) }
