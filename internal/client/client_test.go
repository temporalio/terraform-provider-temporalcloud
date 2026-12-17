package client

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	cloudservicev1 "go.temporal.io/cloud-sdk/api/cloudservice/v1"
	operationv1 "go.temporal.io/cloud-sdk/api/operation/v1"
	"go.temporal.io/cloud-sdk/cloudclient"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeOperationServer struct {
	cloudservicev1.UnimplementedCloudServiceServer
	mu    sync.Mutex
	calls map[string]int
	mode  map[string]string
}

func (s *fakeOperationServer) GetAsyncOperation(_ context.Context, req *cloudservicev1.GetAsyncOperationRequest) (*cloudservicev1.GetAsyncOperationResponse, error) {
	s.mu.Lock()
	s.calls[req.GetAsyncOperationId()]++
	attempt := s.calls[req.GetAsyncOperationId()]
	mode := s.mode[req.GetAsyncOperationId()]
	s.mu.Unlock()

	switch mode {
	case "permission-then-ok":
		if attempt <= 2 {
			return nil, status.Error(codes.PermissionDenied, "request unauthorized")
		}
	case "notfound-then-ok":
		if attempt <= 1 {
			return nil, status.Error(codes.NotFound, "operation not found")
		}
	case "always-permission":
		return nil, status.Error(codes.PermissionDenied, "request unauthorized")
	case "internal":
		return nil, status.Error(codes.Internal, "server exploded")
	}
	return &cloudservicev1.GetAsyncOperationResponse{
		AsyncOperation: &operationv1.AsyncOperation{
			Id:    req.GetAsyncOperationId(),
			State: operationv1.AsyncOperation_STATE_FULFILLED,
		},
	}, nil
}

func startFakeCloudService(t *testing.T) (*Client, *fakeOperationServer, map[string]string) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	fake := &fakeOperationServer{
		calls: map[string]int{},
		mode:  map[string]string{},
	}
	cloudservicev1.RegisterCloudServiceServer(srv, fake)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	cClient, err := cloudclient.New(cloudclient.Options{
		HostPort:      lis.Addr().String(),
		APIKey:        "test-key",
		AllowInsecure: true,
		DisableRetry:  true,
	})
	if err != nil {
		t.Fatalf("cloudclient.New: %v", err)
	}
	t.Cleanup(func() { _ = cClient.Close() })
	return &Client{cClient}, fake, fake.mode
}

func awaitWithTimeout(t *testing.T, c *Client, opID string, timeout time.Duration) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return AwaitAsyncOperation(ctx, c, &operationv1.AsyncOperation{Id: opID})
}

func TestAwaitAsyncOperationRetriesPermissionDenied(t *testing.T) {
	c, fake, modes := startFakeCloudService(t)
	modes["op-permission"] = "permission-then-ok"

	if err := awaitWithTimeout(t, c, "op-permission", 30*time.Second); err != nil {
		t.Fatalf("expected operation to complete after transient PermissionDenied, got: %v", err)
	}
	if fake.calls["op-permission"] != 3 {
		t.Fatalf("expected 3 status calls (2 denied + 1 fulfilled), got %d", fake.calls["op-permission"])
	}
}

func TestAwaitAsyncOperationRetriesNotFound(t *testing.T) {
	c, fake, modes := startFakeCloudService(t)
	modes["op-notfound"] = "notfound-then-ok"

	if err := awaitWithTimeout(t, c, "op-notfound", 30*time.Second); err != nil {
		t.Fatalf("expected operation to complete after transient NotFound, got: %v", err)
	}
	if fake.calls["op-notfound"] != 2 {
		t.Fatalf("expected 2 status calls (1 NotFound + 1 fulfilled), got %d", fake.calls["op-notfound"])
	}
}

func TestAwaitAsyncOperationReportsExhaustedPermissionWindow(t *testing.T) {
	c, fake, modes := startFakeCloudService(t)
	modes["op-denied"] = "always-permission"

	err := awaitWithTimeout(t, c, "op-denied", 60*time.Second)
	if err == nil {
		t.Fatal("expected an error after the propagation retry window")
	}
	if !strings.Contains(err.Error(), "still be propagating") || !strings.Contains(err.Error(), "not authorized") {
		t.Fatalf("expected error to distinguish propagation delay from missing permission, got: %v", err)
	}
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected wrapped PermissionDenied, got: %v", status.Code(err))
	}
	// 1 initial poll + 5 retries configured in defaultAwaitAsyncOperationConfig.
	if fake.calls["op-denied"] != 6 {
		t.Fatalf("expected 6 status calls, got %d", fake.calls["op-denied"])
	}
}

func TestAwaitAsyncOperationFailsFastOnOtherError(t *testing.T) {
	c, fake, modes := startFakeCloudService(t)
	modes["op-internal"] = "internal"

	err := awaitWithTimeout(t, c, "op-internal", 10*time.Second)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "failed to query async operation status") {
		t.Fatalf("unexpected error: %v", err)
	}
	if fake.calls["op-internal"] != 1 {
		t.Fatalf("expected no retry for Internal, got %d calls", fake.calls["op-internal"])
	}
}
