package darfile

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
)

const MaxDARBytes int64 = 512 * 1024 * 1024

const MaxEntryDecompressedBytes int64 = 512 * 1024 * 1024

const MaxTotalDecompressedBytes int64 = 2 * 1024 * 1024 * 1024

var ErrDARTooLarge = errors.New("DAR file exceeds maximum size cap")

var ErrDARBomb = errors.New("DAR decompresses past the decompressed-size cap (possible zip bomb)")

func ReadDARFile(path string) ([]byte, error) {
	return readWithCap(path, MaxDARBytes)
}

func readWithCap(path string, cap int64) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}
	if st.Size() > cap {
		return nil, fmt.Errorf("%w: %s is %d bytes (cap %d)",
			ErrDARTooLarge, path, st.Size(), cap)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, cap))
}

func readZipEntry(f *zip.File, cap int64) ([]byte, error) {
	if cap < 0 {
		cap = 0
	}
	if int64(f.UncompressedSize64) > cap {
		return nil, fmt.Errorf("%w: entry %q declares %d bytes (per-entry cap %d)",
			ErrDARBomb, f.Name, f.UncompressedSize64, cap)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, cap+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > cap {
		return nil, fmt.Errorf("%w: entry %q decompressed past the per-entry cap %d",
			ErrDARBomb, f.Name, cap)
	}
	return data, nil
}
