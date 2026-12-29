package darops

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakePackages struct {
	adminproto.PackageServiceClient
	connected int
	refuse    map[string]error
	calls     []string
}

func (f *fakePackages) answer(method, main string, synchronizerID *string) error {
	on := "-"
	if synchronizerID != nil {
		on = *synchronizerID
	}
	f.calls = append(f.calls, strings.TrimSpace(method+" "+main)+" "+on)
	if synchronizerID == nil && f.connected > 1 && method != "store" {
		return status.Error(codes.FailedPrecondition, needsSynchronizerCode)
	}
	return f.refuse[on]
}

func (f *fakePackages) UploadDar(_ context.Context, in *adminproto.UploadDarRequest, _ ...grpc.CallOption) (*adminproto.UploadDarResponse, error) {
	method := "store"
	if in.GetVetAllPackages() {
		method = "upload"
	}
	if err := f.answer(method, "", in.SynchronizerId); err != nil {
		return nil, err
	}
	return &adminproto.UploadDarResponse{DarIds: []string{"a", "b"}}, nil
}

func (f *fakePackages) ValidateDar(_ context.Context, in *adminproto.ValidateDarRequest, _ ...grpc.CallOption) (*adminproto.ValidateDarResponse, error) {
	if err := f.answer("validate", "", in.SynchronizerId); err != nil {
		return nil, err
	}
	return &adminproto.ValidateDarResponse{MainPackageId: "a"}, nil
}

func (f *fakePackages) VetDar(_ context.Context, in *adminproto.VetDarRequest, _ ...grpc.CallOption) (*adminproto.VetDarResponse, error) {
	return &adminproto.VetDarResponse{}, f.answer("vet", in.GetMainPackageId(), in.SynchronizerId)
}

func (f *fakePackages) UnvetDar(_ context.Context, in *adminproto.UnvetDarRequest, _ ...grpc.CallOption) (*adminproto.UnvetDarResponse, error) {
	return &adminproto.UnvetDarResponse{}, f.answer("unvet", in.GetMainPackageId(), in.SynchronizerId)
}

func on(ids ...string) Synchronizers {
	return func(context.Context) ([]Synchronizer, error) {
		var out []Synchronizer
		for _, id := range ids {
			out = append(out, Synchronizer{Alias: id + "-alias", ID: id})
		}
		return out, nil
	}
}

func unreadable(context.Context) ([]Synchronizer, error) {
	return nil, errors.New("the ledger is down")
}

func TestSynchronizers_EveryCallCoversEachOne(t *testing.T) {
	ctx := context.Background()
	calls := map[string]func(*fakePackages, Synchronizers) error{
		"upload": func(f *fakePackages, on Synchronizers) error {
			ids, err := Upload(ctx, f, &adminproto.UploadDarRequest{VetAllPackages: true}, on)
			if err == nil && !slices.Equal(ids, []string{"a", "b"}) {
				t.Errorf("ids = %v", ids)
			}
			return err
		},
		"store": func(f *fakePackages, on Synchronizers) error {
			_, err := Upload(ctx, f, &adminproto.UploadDarRequest{}, on)
			return err
		},
		"validate": func(f *fakePackages, on Synchronizers) error {
			id, err := Validate(ctx, f, &adminproto.ValidateDarRequest{}, on)
			if err == nil && id != "a" {
				t.Errorf("main = %q", id)
			}
			return err
		},
		"vet":   func(f *fakePackages, on Synchronizers) error { return Vet(ctx, f, "a", on) },
		"unvet": func(f *fakePackages, on Synchronizers) error { return Unvet(ctx, f, "a", on) },
	}
	for name, want := range map[string]struct{ one, two []string }{
		"upload":   {[]string{"upload -"}, []string{"upload s1", "vet a s2", "vet b s2"}},
		"store":    {[]string{"store -"}, []string{"store -"}},
		"validate": {[]string{"validate -"}, []string{"validate s1", "validate s2"}},
		"vet":      {[]string{"vet a -"}, []string{"vet a s1", "vet a s2"}},
		"unvet":    {[]string{"unvet a -"}, []string{"unvet a s1", "unvet a s2"}},
	} {
		one, two := &fakePackages{connected: 1}, &fakePackages{connected: 2}
		if err := calls[name](one, on("s1")); err != nil || !slices.Equal(one.calls, want.one) {
			t.Errorf("%s with one synchronizer: %v, %v", name, one.calls, err)
		}
		if err := calls[name](two, on("s1", "s2")); err != nil || !slices.Equal(two.calls, want.two) {
			t.Errorf("%s with two synchronizers: %v, %v", name, two.calls, err)
		}
	}
}

func TestSynchronizers_WhenTheyCannotBeRead(t *testing.T) {
	ctx := context.Background()
	one := &fakePackages{connected: 1}
	if err := Unvet(ctx, one, "a", unreadable); err != nil {
		t.Errorf("one synchronizer: %v", err)
	}
	two := &fakePackages{connected: 2}
	err := Unvet(ctx, two, "a", unreadable)
	if err == nil || !strings.Contains(err.Error(), needsSynchronizerCode) || !strings.Contains(err.Error(), "the ledger is down") {
		t.Errorf("two synchronizers: %v", err)
	}
	other := &fakePackages{connected: 1, refuse: map[string]error{"-": errors.New("no such DAR")}}
	if err := Unvet(ctx, other, "a", unreadable); err == nil || err.Error() != "no such DAR" {
		t.Errorf("another error: %v", err)
	}
}

func TestSynchronizers_OneFailureDoesNotHideTheRest(t *testing.T) {
	ctx := context.Background()
	refused := errors.New("refused")
	f := &fakePackages{connected: 2, refuse: map[string]error{"s1": refused}}
	if err := Vet(ctx, f, "a", on("s1", "s2")); !errors.Is(err, refused) || err.Error() != "on s1-alias: refused" || len(f.calls) != 2 {
		t.Errorf("vet: %v, %v", f.calls, err)
	}
	f = &fakePackages{connected: 2, refuse: map[string]error{"s2": refused}}
	ids, err := Upload(ctx, f, &adminproto.UploadDarRequest{VetAllPackages: true}, on("s1", "s2"))
	if !errors.Is(err, refused) || !slices.Equal(ids, []string{"a", "b"}) {
		t.Errorf("upload: %v, %v", ids, err)
	}
}
