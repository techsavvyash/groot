package groot

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/danielgtaylor/huma/v2"
)

func TestReservedHiddenRegistrationBlocksServing(t *testing.T) {
	rt, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	huma.Register(rt.HTTP, huma.Operation{Method: "POST", Path: "/%6dcp/reports", Hidden: true},
		func(context.Context, *struct{}) (*struct{}, error) { return nil, nil })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := rt.Serve(ctx, listener); !errors.Is(err, errReservedRoute) {
		t.Fatalf("reserved registration reached serving: %v", err)
	}
}
