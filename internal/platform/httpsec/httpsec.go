package httpsec

import (
	"net"
	"strings"
)

func CheckOriginAgainstHost(origin, referer, host string) error {
	if host == "" {
		return ErrMissingHost
	}
	if origin == "" {
		origin = referer
	}
	if origin == "" {
		return ErrMissingOrigin
	}
	originHost := StripOriginToHost(origin)
	if originHost == "" {
		return ErrMalformedOrigin
	}
	if !HostsMatch(originHost, host) {
		return ErrOriginMismatch
	}
	return nil
}

func StripOriginToHost(origin string) string {
	const sep = "://"
	i := strings.Index(origin, sep)
	if i < 0 {
		return ""
	}
	rest := origin[i+len(sep):]
	if j := strings.IndexAny(rest, "/?"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func HostsMatch(a, b string) bool {
	return a == b ||
		strings.HasPrefix(b, a+":") ||
		strings.HasPrefix(a, b+":")
}

func IsLoopbackHost(host string, extraAllowed ...string) bool {
	h := hostPart(host)
	if h == "" {
		return false
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	for _, allowed := range extraAllowed {
		a := hostPart(allowed)
		if a == "" {
			continue
		}
		if strings.EqualFold(h, a) {
			return true
		}
	}
	return false
}

func hostPart(host string) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		return host[1 : len(host)-1]
	}
	return host
}

type hostErr string

func (e hostErr) Error() string { return string(e) }

const (
	ErrMissingHost     = hostErr("request has no Host header")
	ErrMissingOrigin   = hostErr("missing Origin and Referer headers")
	ErrMalformedOrigin = hostErr("Origin/Referer header malformed")
	ErrOriginMismatch  = hostErr("Origin/Referer host does not match server")
	ErrHostNotAllowed  = hostErr("Host header is not an allowed loopback name")
)
