package server

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/7csc/nendo/internal/api"
	"github.com/7csc/nendo/internal/domain"
	"google.golang.org/grpc/metadata"
	// "google.golang.org/grpc"
)

// MockContainerService
type MockContainerService struct {
	PullImageFunc       func(ctx context.Context, name string, onProgress func(int64, int64)) error
	RunContainerFunc    func(ctx context.Context, id, imageName string, command []string, outputWriter io.Writer) error
	StopContainerFunc   func(ctx context.Context, id string) error
	RemoveContainerFunc func(ctx context.Context, id string) error
	ListContainersFunc  func(ctx context.Context) []*domain.ContainerMetadata
	ExecContainerFunc   func(ctx context.Context, id string, command []string, stdin io.Reader, stdout, stderr io.Writer) error
}

func (m *MockContainerService) PullImage(ctx context.Context, name string, onProgress func(int64, int64)) error {
	return m.PullImageFunc(ctx, name, onProgress)
}
func (m *MockContainerService) RunContainer(ctx context.Context, id, imageName string, command []string, outputWriter io.Writer) error {
	return m.RunContainerFunc(ctx, id, imageName, command, outputWriter)
}
func (m *MockContainerService) StopContainer(ctx context.Context, id string) error {
	return m.StopContainerFunc(ctx, id)
}
func (m *MockContainerService) RemoveContainer(ctx context.Context, id string) error {
	return m.RemoveContainerFunc(ctx, id)
}
func (m *MockContainerService) ListContainers(ctx context.Context) []*domain.ContainerMetadata {
	return m.ListContainersFunc(ctx)
}
func (m *MockContainerService) ExecContainer(ctx context.Context, id string, command []string, stdin io.Reader, stdout, stderr io.Writer) error {
	return m.ExecContainerFunc(ctx, id, command, stdin, stdout, stderr)
}

type mockPullImageStream struct {
	// grpc.ServerStream
	ctx  context.Context
	sent []*api.PullImageResponse
}

func (m *mockPullImageStream) Context() context.Context {
	if m.ctx != nil {
		return m.ctx
	}
	return context.Background()
}

func (m *mockPullImageStream) Send(resp *api.PullImageResponse) error {
	m.sent = append(m.sent, resp)
	return nil
}

func (m *mockPullImageStream) SetHeader(metadata.MD) error  { return nil }
func (m *mockPullImageStream) SendHeader(metadata.MD) error { return nil }
func (m *mockPullImageStream) SetTrailer(metadata.MD)       {}
func (m *mockPullImageStream) SendMsg(any) error            { return nil }
func (m *mockPullImageStream) RecvMsg(any) error            { return nil }

func TestGRPCServer_PullImage(t *testing.T) {
	mockUC := &MockContainerService{
		PullImageFunc: func(ctx context.Context, name string, onProgress func(int64, int64)) error {
			if name != "alpine" {
				return errors.New("image not found")
			}
			onProgress(100, 100)
			return nil
		},
	}
	server := &GRPCServer{Usecase: mockUC}

	req := &api.PullImageRequest{ImageName: "alpine"}
	stream := &mockPullImageStream{}

	err := server.PullImage(req, stream)
	if err != nil {
		t.Errorf("PullImage failed: %v", err)
	}

	if len(stream.sent) == 0 {
		t.Error("Expected at least one response")
	}
}

func TestGRPCServer_ListContainers(t *testing.T) {
	mockUC := &MockContainerService{
		ListContainersFunc: func(ctx context.Context) []*domain.ContainerMetadata {
			return []*domain.ContainerMetadata{
				{ID: "c1", Image: "img1", Status: "running"},
			}
		},
	}
	server := &GRPCServer{Usecase: mockUC}

	resp, err := server.ListContainers(context.Background(), &api.ListContainersRequest{})
	if err != nil {
		t.Fatalf("ListContainers failed: %v", err)
	}

	if len(resp.Containers) != 1 {
		t.Errorf("Expected 1 container, got %d", len(resp.Containers))
	}
	if resp.Containers[0].Id != "c1" {
		t.Errorf("Expected ID c1, got %s", resp.Containers[0].Id)
	}
}

func TestGRPCServer_RemoveContainer(t *testing.T) {
	mockUC := &MockContainerService{
		RemoveContainerFunc: func(ctx context.Context, id string) error {
			if id == "c1" {
				return nil
			}
			return errors.New("not found")
		},
	}
	server := &GRPCServer{Usecase: mockUC}

	_, err := server.RemoveContainer(context.Background(), &api.RemoveContainerRequest{ContainerId: "c1"})
	if err != nil {
		t.Errorf("RemoveContainer failed: %v", err)
	}
}
