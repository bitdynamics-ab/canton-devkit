package snapshotfile

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

const (
	DataMountLegacy    = "/var/lib/postgresql/data"
	DataMountMajor18   = "/var/lib/postgresql"
	pgFirstMajorOnRoot = 18
)

var volumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

func DataVolume(composeProject string, db *types.SnapshotDatabase) (string, error) {
	if !volumeName.MatchString(db.VolumeSuffix) {
		return "", fmt.Errorf("corrupt archive: volume_suffix %q is not part of a Docker volume name", db.VolumeSuffix)
	}
	return composeProject + "_" + db.VolumeSuffix, nil
}

func DataMountFor(image string) string {
	if major, ok := postgresMajor(image); ok && major < pgFirstMajorOnRoot {
		return DataMountLegacy
	}
	return DataMountMajor18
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

func DataMount(db *types.SnapshotDatabase) (string, error) {
	switch db.PgDataMount {
	case "":
		return DataMountFor(db.PostgresImage), nil
	case DataMountMajor18, DataMountLegacy:
		return db.PgDataMount, nil
	default:
		return "", fmt.Errorf("unsupported snapshot: pg_data_mount %q is not %s or %s",
			db.PgDataMount, DataMountMajor18, DataMountLegacy)
	}
}
