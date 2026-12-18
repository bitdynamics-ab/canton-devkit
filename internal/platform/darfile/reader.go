package darfile

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
)

type Info struct {
	Path          string         `json:"path"`
	Manifest      *Manifest      `json:"manifest"`
	MainPackageID string         `json:"main_package_id"`
	Packages      []*PackageMeta `json:"packages"`
	SHA256        string         `json:"sha256"`
}

func (i *Info) MainPackage() *PackageMeta {
	for _, p := range i.Packages {
		if p.IsMain {
			return p
		}
	}
	return nil
}

func (i *Info) PackageByID(id string) *PackageMeta {
	for _, p := range i.Packages {
		if p.PackageID == id {
			return p
		}
	}
	return nil
}

func Open(path string) (*Info, error) {
	raw, err := ReadDARFile(path)
	if err != nil {
		return nil, err
	}
	return decodeDARBytes(raw, path)
}

func OpenBytes(raw []byte) (*Info, error) {
	return decodeDARBytes(raw, "")
}

func decodeDARBytes(raw []byte, path string) (*Info, error) {
	fileSum := sha256.Sum256(raw)

	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("open zip %s: %w", path, err)
	}

	entries := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		entries[f.Name] = f
	}

	remaining := MaxTotalDecompressedBytes

	manifestFile, ok := entries["META-INF/MANIFEST.MF"]
	if !ok {
		return nil, fmt.Errorf("%s: missing META-INF/MANIFEST.MF", path)
	}
	manifestBytes, err := readZipEntry(manifestFile, entryCap(remaining))
	if err != nil {
		return nil, fmt.Errorf("read manifest of %s: %w", path, err)
	}
	remaining -= int64(len(manifestBytes))
	manifest, err := parseManifest(bytes.NewReader(manifestBytes))
	if err != nil {
		return nil, fmt.Errorf("parse manifest of %s: %w", path, err)
	}

	packages := make([]*PackageMeta, 0, len(manifest.Dalfs))
	for _, dalfPath := range manifest.Dalfs {
		f, ok := entries[dalfPath]
		if !ok {
			return nil, fmt.Errorf("%s: dalf %q listed in manifest but missing from archive", path, dalfPath)
		}
		pkg, n, err := readDalf(f, dalfPath, entryCap(remaining))
		if err != nil {
			return nil, fmt.Errorf("decode %s/%s: %w", path, dalfPath, err)
		}
		remaining -= n
		pkg.IsMain = (dalfPath == manifest.MainDalf)
		packages = append(packages, pkg)
	}

	sort.SliceStable(packages, func(i, j int) bool {
		if packages[i].IsMain != packages[j].IsMain {
			return packages[i].IsMain
		}
		if packages[i].Name != packages[j].Name {
			return packages[i].Name < packages[j].Name
		}
		return packages[i].Version < packages[j].Version
	})

	info := &Info{
		Path:     path,
		Manifest: manifest,
		Packages: packages,
		SHA256:   hex.EncodeToString(fileSum[:]),
	}
	if main := info.MainPackage(); main != nil {
		info.MainPackageID = main.PackageID
	}
	return info, nil
}

func entryCap(remaining int64) int64 {
	if remaining < MaxEntryDecompressedBytes {
		if remaining < 0 {
			return 0
		}
		return remaining
	}
	return MaxEntryDecompressedBytes
}

func readDalf(f *zip.File, dalfPath string, cap int64) (*PackageMeta, int64, error) {
	data, err := readZipEntry(f, cap)
	if err != nil {
		return nil, 0, err
	}
	sum := sha256.Sum256(data)

	pkgID, lfMajor, lfMinor, err := decodeArchiveEnvelope(data)
	if err != nil {
		return nil, 0, fmt.Errorf("envelope: %w", err)
	}

	name, version, hashFromName := parseDalfFilename(dalfPath)

	if hashFromName != "" && pkgID != "" && hashFromName != pkgID {
		return nil, 0, fmt.Errorf("package id mismatch: filename %q says %s, envelope says %s",
			dalfPath, hashFromName, pkgID)
	}
	if pkgID == "" {
		pkgID = hashFromName
	}

	meta := &PackageMeta{
		PackageID: pkgID,
		Name:      name,
		Version:   version,
		LFMajor:   lfMajor,
		LFMinor:   lfMinor,
		SizeBytes: int64(len(data)),
		SHA256:    hex.EncodeToString(sum[:]),
	}
	if c, ok := InspectDalf(data); ok {
		meta.Contents = c
	}
	return meta, int64(len(data)), nil
}
