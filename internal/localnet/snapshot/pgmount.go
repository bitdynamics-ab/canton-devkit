package snapshot

import (
	"strconv"
	"strings"
)

const (
	pgDataMountLegacy  = "/var/lib/postgresql/data"
	pgDataMountMajor18 = "/var/lib/postgresql"
	pgFirstMajorOnRoot = 18
)

func postgresDataMount(image string) string {
	if major, ok := postgresMajor(image); ok && major < pgFirstMajorOnRoot {
		return pgDataMountLegacy
	}
	return pgDataMountMajor18
}

func postgresMajor(image string) (int, bool) {
	ref, _, _ := strings.Cut(image, "@")
	repo := ref[strings.LastIndexByte(ref, '/')+1:]
	_, tag, tagged := strings.Cut(repo, ":")
	if !tagged {
		return 0, false
	}
	digits := tag[:len(tag)-len(strings.TrimLeft(tag, "0123456789"))]
	major, err := strconv.Atoi(digits)
	return major, err == nil
}
