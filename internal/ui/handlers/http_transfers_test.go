package handlers

import (
	"net/http"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestHandlePendingTransfersList_NoEndpointIs503(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CANTON_DEVKIT_REGISTRY", dir)
	const inst = "wire-transfers-list"
	if err := registry.Write(&registry.State{SchemaVersion: 1, Name: inst}); err != nil {
		t.Fatalf("registry.Write: %v", err)
	}
	srv := tokensSrv(t)
	resp, err := http.Get(srv.URL + "/api/tokens/transfers?instance=" + inst)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		t.Fatalf("transfers-list route not wired: status %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
}
