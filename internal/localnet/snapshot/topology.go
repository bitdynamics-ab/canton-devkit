package snapshot

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

const (
	archiveTopologyDir = "topology/"
	maxTopologyEntry   = 4 << 20
)

var topologyFiles = []string{localnet.TopologyInputFile, localnet.TopologyPlanFile}

func writeTopologyEntries(tw *tar.Writer, state *registry.State) error {
	if state.Topology == nil || state.Topology.Digest == "" {
		return nil
	}
	dir := localnet.TopologyDir(state.Name)
	for _, file := range topologyFiles {
		body, err := os.ReadFile(filepath.Join(dir, file))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := writeTarEntry(tw, archiveTopologyDir+file, body); err != nil {
			return err
		}
	}
	return nil
}

func readTopologyEntries(tr *tar.Reader) (map[string][]byte, error) {
	files := map[string][]byte{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read the topology files: %w", err)
		}
		file, ok := topologyEntry(hdr.Name)
		if !ok {
			continue
		}
		if hdr.Size > maxTopologyEntry {
			return nil, fmt.Errorf("%s is %d bytes, more than a topology file can be", hdr.Name, hdr.Size)
		}
		body, err := io.ReadAll(io.LimitReader(tr, hdr.Size))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", hdr.Name, err)
		}
		files[file] = body
	}
}

func topologyEntry(name string) (string, bool) {
	for _, file := range topologyFiles {
		if name == archiveTopologyDir+file {
			return file, true
		}
	}
	return "", false
}

func restoreTopologyFiles(name string, files map[string][]byte) error {
	if len(files) == 0 {
		return nil
	}
	dir := localnet.TopologyDir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, file := range topologyFiles {
		path := filepath.Join(dir, file)
		body, ok := files[file]
		if !ok {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		if err := os.WriteFile(path, body, 0o644); err != nil {
			return err
		}
	}
	return nil
}
