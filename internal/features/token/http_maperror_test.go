package token

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestMapTokenError(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantCode int
	}{
		{"nil → 204", nil, http.StatusNoContent},
		{"needs-v2 → 412", ErrNeedsV2LocalNet, http.StatusPreconditionFailed},
		{"unresolved endpoint → 503", ErrUnresolvedLedgerEndpoint, http.StatusServiceUnavailable},
		{"plain validation → 400", errors.New("amount must be > 0"), http.StatusBadRequest},
		{"grpc NotFound → 404", status.Error(codes.NotFound, "no such instrument"), http.StatusNotFound},
		{"grpc PermissionDenied → 403", status.Error(codes.PermissionDenied, "nope"), http.StatusForbidden},
		{"grpc Unauthenticated → 403", status.Error(codes.Unauthenticated, "no token"), http.StatusForbidden},
		{"grpc InvalidArgument → 400", status.Error(codes.InvalidArgument, "bad arg"), http.StatusBadRequest},
		{"grpc Unavailable → 503", status.Error(codes.Unavailable, "down"), http.StatusServiceUnavailable},
		{"grpc DeadlineExceeded → 503", status.Error(codes.DeadlineExceeded, "slow"), http.StatusServiceUnavailable},
		{"grpc Internal → 502", status.Error(codes.Internal, "boom"), http.StatusBadGateway},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mapTokenError(rec, tc.err, "mint")
			if rec.Code != tc.wantCode {
				t.Errorf("status = %d, want %d (body=%s)", rec.Code, tc.wantCode, rec.Body.String())
			}
		})
	}
}

func TestMapTokenError_5xxRedactsDetail(t *testing.T) {
	rec := httptest.NewRecorder()
	mapTokenError(rec, status.Error(codes.Internal, "secret-internal-detail"), "mint")
	if got := rec.Body.String(); strings.Contains(got, "secret-internal-detail") {
		t.Errorf("5xx body leaked the gRPC detail: %s", got)
	}
}

func TestMapTokenError_AWaitThatRanOutCanBeRetried(t *testing.T) {
	setContractWait(t, 20*time.Millisecond, time.Millisecond)
	unanswered := awaitContract(context.Background(), &lateContract{silent: true}, "app-user", "00ab")
	for name, err := range map[string]error{
		"no answer":          fmt.Errorf("accept mint offer: %w", unanswered),
		"interrupted":        fmt.Errorf("accept mint offer: %w", context.Canceled),
		"the caller's limit": fmt.Errorf("accept mint offer: %w", context.DeadlineExceeded),
	} {
		rec := httptest.NewRecorder()
		mapTokenError(rec, err, "mint")
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: HTTP %d, want 503: %v", name, rec.Code, err)
		}
	}
}
