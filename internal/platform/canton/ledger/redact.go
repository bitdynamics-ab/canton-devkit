package ledger

import "regexp"

var jwtPattern = regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)

func RedactJWTs(s string) string { return jwtPattern.ReplaceAllString(s, "[redacted-jwt]") }
