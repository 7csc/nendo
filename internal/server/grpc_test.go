package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/7csc/nendo/internal/api"
	"github.com/7csc/nendo/internal/domain"
	"github.com/7csc/nendo/internal/usecase"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
)

// MockContainerService
type MockContainerService struct {
	PullImageFunc       func(ctx context.Context, name string, onProgress func(int64, int64)) error
	RunContainerFunc    func(ctx context.Context, id, imageName string, command []string, outputWriter io.Writer) error
	StopContainerFunc   func(ctx context.Context, id string) error
	RemoveContainerFunc func(ctx context.Context, id string) error
	ListContainersFunc  func(ctx context.Context) []*domain.ContainerMetadata
	ExecContainerFunc   func(ctx context.Context, id string, opts usecase.ExecOptions) (int, error)
	ContainerLogsFunc   func(ctx context.Context, id string, follow bool, w io.Writer) error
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
func (m *MockContainerService) ExecContainer(ctx context.Context, id string, opts usecase.ExecOptions) (int, error) {
	return m.ExecContainerFunc(ctx, id, opts)
}
func (m *MockContainerService) ContainerLogs(ctx context.Context, id string, follow bool, w io.Writer) error {
	return m.ContainerLogsFunc(ctx, id, follow, w)
}

// mockServerStream records the messages sent on a server stream. Messages
// are cloned since the server may reuse the underlying buffers.
type mockServerStream[Res proto.Message] struct {
	grpc.ServerStream

	ctx  context.Context
	mu   sync.Mutex
	sent []Res
	// onSend is called after each message has been recorded.
	onSend func(Res)
}

func (m *mockServerStream[Res]) Context() context.Context {
	if m.ctx != nil {
		return m.ctx
	}
	return context.Background()
}

func (m *mockServerStream[Res]) Send(resp Res) error {
	if err := m.Context().Err(); err != nil {
		return err
	}
	m.mu.Lock()
	m.sent = append(m.sent, proto.Clone(resp).(Res))
	m.mu.Unlock()
	if m.onSend != nil {
		m.onSend(resp)
	}
	return nil
}

func (m *mockServerStream[Res]) Sent() []Res {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Res(nil), m.sent...)
}

func (m *mockServerStream[Res]) SetHeader(metadata.MD) error  { return nil }
func (m *mockServerStream[Res]) SendHeader(metadata.MD) error { return nil }
func (m *mockServerStream[Res]) SetTrailer(metadata.MD)       {}

// mockExecStream is a bidirectional exec stream fed from a fixed list of requests.
type mockExecStream struct {
	mockServerStream[*api.ExecResponse]
	requests chan *api.ExecRequest
}

func newMockExecStream(requests ...*api.ExecRequest) *mockExecStream {
	ch := make(chan *api.ExecRequest, len(requests))
	for _, r := range requests {
		ch <- r
	}
	close(ch)
	return &mockExecStream{requests: ch}
}

func (m *mockExecStream) Recv() (*api.ExecRequest, error) {
	req, ok := <-m.requests
	if !ok {
		return nil, io.EOF
	}
	return req, nil
}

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
	stream := &mockServerStream[*api.PullImageResponse]{}

	err := server.PullImage(req, stream)
	if err != nil {
		t.Errorf("PullImage failed: %v", err)
	}

	if len(stream.Sent()) != 2 {
		t.Errorf("Expected progress and completion responses, got %d", len(stream.Sent()))
	}
}

func TestGRPCServer_RunContainer_StreamsOutput(t *testing.T) {
	mockUC := &MockContainerService{
		RunContainerFunc: func(ctx context.Context, id, imageName string, command []string, w io.Writer) error {
			go func() {
				// Multi-byte characters split across writes must survive.
				w.Write([]byte("こん"))
				w.Write([]byte{0xe3})
				w.Write([]byte{0x81, 0xab, 0xe3, 0x81, 0xa1, 0xe3, 0x81, 0xaf, '\n'})
				w.(io.Closer).Close()
			}()
			return nil
		},
	}
	server := &GRPCServer{Usecase: mockUC}
	stream := &mockServerStream[*api.RunContainerResponse]{}

	if err := server.RunContainer(&api.RunContainerRequest{ContainerId: "c1"}, stream); err != nil {
		t.Fatalf("RunContainer failed: %v", err)
	}

	sent := stream.Sent()
	if len(sent) == 0 || sent[0].ContainerId != "c1" {
		t.Fatalf("Expected the first response to carry the container ID, got %v", sent)
	}
	var out bytes.Buffer
	for _, resp := range sent[1:] {
		out.Write(resp.Output)
	}
	if out.String() != "こんにちは\n" {
		t.Errorf("Unexpected output: %q", out.String())
	}
}

func TestGRPCServer_RunContainer_Detach(t *testing.T) {
	var output io.Writer
	mockUC := &MockContainerService{
		RunContainerFunc: func(ctx context.Context, id, imageName string, command []string, w io.Writer) error {
			// The container keeps running silently.
			output = w
			return nil
		},
	}
	server := &GRPCServer{Usecase: mockUC}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := &mockServerStream[*api.RunContainerResponse]{ctx: ctx}
	// The client detaches right after the container has started.
	stream.onSend = func(*api.RunContainerResponse) { cancel() }

	done := make(chan error, 1)
	go func() {
		done <- server.RunContainer(&api.RunContainerRequest{ContainerId: "c1"}, stream)
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("RunContainer failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunContainer did not return after the client detached")
	}

	// Later output must fail fast rather than block the container.
	writeDone := make(chan error, 1)
	go func() {
		_, err := output.Write([]byte("late output"))
		writeDone <- err
	}()
	select {
	case err := <-writeDone:
		if err == nil {
			t.Error("Expected write after detach to fail")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Write after detach blocked")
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

func TestGRPCServer_ExecContainer(t *testing.T) {
	var gotOpts usecase.ExecOptions
	var gotResize usecase.TerminalSize
	mockUC := &MockContainerService{
		ExecContainerFunc: func(ctx context.Context, id string, opts usecase.ExecOptions) (int, error) {
			if id != "c1" {
				return -1, errors.New("not found")
			}
			gotOpts = opts
			input, err := io.ReadAll(opts.Stdin)
			if err != nil {
				return -1, err
			}
			select {
			case gotResize = <-opts.Resize:
			default:
			}

			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				opts.Stdout.Write([]byte("in: "))
				opts.Stdout.Write(input)
			}()
			go func() {
				defer wg.Done()
				opts.Stderr.Write([]byte("warning"))
			}()
			wg.Wait()
			return 3, nil
		},
	}
	server := &GRPCServer{Usecase: mockUC}

	stream := newMockExecStream(
		&api.ExecRequest{Data: &api.ExecRequest_Start{Start: &api.ExecStart{
			ContainerId: "c1",
			Command:     []string{"sh"},
			Tty:         true,
			Size:        &api.TerminalSize{Rows: 24, Cols: 80},
		}}},
		&api.ExecRequest{Data: &api.ExecRequest_Stdin{Stdin: []byte("ab")}},
		&api.ExecRequest{Data: &api.ExecRequest_Resize{Resize: &api.TerminalSize{Rows: 30, Cols: 100}}},
		&api.ExecRequest{Data: &api.ExecRequest_Stdin{Stdin: []byte("c")}},
	)

	if err := server.ExecContainer(stream); err != nil {
		t.Fatalf("ExecContainer failed: %v", err)
	}

	if !gotOpts.Tty || strings.Join(gotOpts.Command, " ") != "sh" {
		t.Errorf("Unexpected options: %+v", gotOpts)
	}
	if gotOpts.Size != (usecase.TerminalSize{Rows: 24, Cols: 80}) {
		t.Errorf("Unexpected initial size: %+v", gotOpts.Size)
	}
	if gotResize != (usecase.TerminalSize{Rows: 30, Cols: 100}) {
		t.Errorf("Unexpected resize: %+v", gotResize)
	}

	sent := stream.Sent()
	var stdout, stderr bytes.Buffer
	for _, resp := range sent {
		stdout.Write(resp.Stdout)
		stderr.Write(resp.Stderr)
	}
	if stdout.String() != "in: abc" {
		t.Errorf("Unexpected stdout: %q", stdout.String())
	}
	if stderr.String() != "warning" {
		t.Errorf("Unexpected stderr: %q", stderr.String())
	}

	last := sent[len(sent)-1]
	if last.ExitCode == nil || last.GetExitCode() != 3 {
		t.Errorf("Expected the last message to carry exit code 3, got %v", last)
	}
}

func TestGRPCServer_ExecContainer_RequiresStart(t *testing.T) {
	server := &GRPCServer{Usecase: &MockContainerService{}}
	stream := newMockExecStream(&api.ExecRequest{Data: &api.ExecRequest_Stdin{Stdin: []byte("x")}})
	if err := server.ExecContainer(stream); err == nil {
		t.Error("Expected error, got nil")
	}
}

func TestGRPCServer_ContainerLogs(t *testing.T) {
	logs := bytes.Repeat([]byte("0123456789"), 7*1024)
	mockUC := &MockContainerService{
		ContainerLogsFunc: func(ctx context.Context, id string, follow bool, w io.Writer) error {
			if !follow {
				t.Error("Expected follow to be passed through")
			}
			_, err := w.Write(logs)
			return err
		},
	}
	server := &GRPCServer{Usecase: mockUC}
	stream := &mockServerStream[*api.ContainerLogsResponse]{}

	if err := server.ContainerLogs(&api.ContainerLogsRequest{ContainerId: "c1", Follow: true}, stream); err != nil {
		t.Fatalf("ContainerLogs failed: %v", err)
	}

	var got bytes.Buffer
	for _, resp := range stream.Sent() {
		if len(resp.Data) > streamChunkSize {
			t.Errorf("Message of %d bytes exceeds chunk size", len(resp.Data))
		}
		got.Write(resp.Data)
	}
	if !bytes.Equal(got.Bytes(), logs) {
		t.Errorf("Received %d bytes, want %d", got.Len(), len(logs))
	}
}
