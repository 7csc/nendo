package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/7csc/nendo/internal/api"
	"github.com/7csc/nendo/internal/usecase"
	"google.golang.org/protobuf/proto"
)

const streamChunkSize = 32 * 1024

type GRPCServer struct {
	api.UnimplementedContainerServiceServer
	Usecase usecase.ContainerService
}

func (s *GRPCServer) PullImage(req *api.PullImageRequest, stream api.ContainerService_PullImageServer) error {
	onProgress := func(current, total int64) {
		// Progress is best effort; a failed send surfaces as a cancelled stream.
		_ = stream.Send(&api.PullImageResponse{
			Current: current,
			Total:   total,
		})
	}

	err := s.Usecase.PullImage(stream.Context(), req.ImageName, onProgress)
	if err != nil {
		return err
	}
	return stream.Send(&api.PullImageResponse{Message: "Image pulled successfully"})
}

func (s *GRPCServer) RunContainer(req *api.RunContainerRequest, stream api.ContainerService_RunContainerServer) error {
	ctx := stream.Context()
	pr, pw := io.Pipe()
	// Once we stop reading, writes to pw fail instead of blocking.
	defer pr.Close()

	err := s.Usecase.RunContainer(ctx, req.ContainerId, req.ImageName, req.Command, pw)
	if err != nil {
		return err
	}

	if err := stream.Send(&api.RunContainerResponse{ContainerId: req.ContainerId}); err != nil {
		return err
	}

	// Stop streaming when the client goes away (e.g. a detached run), even
	// if the container produces no output.
	stop := context.AfterFunc(ctx, func() {
		pr.CloseWithError(ctx.Err())
	})
	defer stop()

	buf := make([]byte, streamChunkSize)
	for {
		n, err := pr.Read(buf)
		if n > 0 {
			if sendErr := stream.Send(&api.RunContainerResponse{Output: buf[:n]}); sendErr != nil {
				return sendErr
			}
		}
		if err != nil {
			if err == io.EOF || ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
}

func (s *GRPCServer) RemoveContainer(ctx context.Context, req *api.RemoveContainerRequest) (*api.RemoveContainerResponse, error) {
	err := s.Usecase.RemoveContainer(ctx, req.ContainerId)
	if err != nil {
		return nil, err
	}
	return &api.RemoveContainerResponse{Message: "Container removed"}, nil
}

func (s *GRPCServer) StopContainer(ctx context.Context, req *api.StopContainerRequest) (*api.StopContainerResponse, error) {
	err := s.Usecase.StopContainer(ctx, req.ContainerId)
	if err != nil {
		return nil, err
	}
	return &api.StopContainerResponse{Message: "Container stopped"}, nil
}

func (s *GRPCServer) ListContainers(ctx context.Context, req *api.ListContainersRequest) (*api.ListContainersResponse, error) {
	metas := s.Usecase.ListContainers(ctx)
	var infos []*api.ContainerInfo
	for _, meta := range metas {
		infos = append(infos, &api.ContainerInfo{
			Id:        meta.ID,
			Image:     meta.Image,
			Status:    meta.Status,
			CreatedAt: meta.CreatedAt.Format(time.RFC3339),
		})
	}
	return &api.ListContainersResponse{Containers: infos}, nil
}

func (s *GRPCServer) ExecContainer(stream api.ContainerService_ExecContainerServer) error {
	req, err := stream.Recv()
	if err != nil {
		return err
	}

	startInfo := req.GetStart()
	if startInfo == nil {
		return errors.New("first message must be ExecStart")
	}

	slog.Info("Exec requesting", "id", startInfo.ContainerId, "cmd", startInfo.Command, "tty", startInfo.Tty)

	// gRPC streams do not support concurrent Send calls, but stdout and
	// stderr are written from different goroutines.
	send := &lockedSender{stream: stream}
	resize := make(chan usecase.TerminalSize, 1)

	code, err := s.Usecase.ExecContainer(stream.Context(), startInfo.ContainerId, usecase.ExecOptions{
		Command: startInfo.Command,
		Tty:     startInfo.Tty,
		Size:    toTerminalSize(startInfo.Size),
		Resize:  resize,
		Stdin:   &execStdinAdapter{stream: stream, resize: resize},
		Stdout:  &execOutputWriter{send: send},
		Stderr:  &execOutputWriter{send: send, stderr: true},
	})
	if err != nil {
		slog.Error("Exec failed", "error", err)
		return err
	}
	return send.Send(&api.ExecResponse{ExitCode: proto.Int32(int32(code))})
}

func toTerminalSize(size *api.TerminalSize) usecase.TerminalSize {
	const maxSize = 1<<16 - 1
	return usecase.TerminalSize{
		Rows: uint16(min(size.GetRows(), maxSize)),
		Cols: uint16(min(size.GetCols(), maxSize)),
	}
}

type lockedSender struct {
	mu     sync.Mutex
	stream api.ContainerService_ExecContainerServer
}

func (l *lockedSender) Send(resp *api.ExecResponse) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stream.Send(resp)
}

// execOutputWriter sends everything written to it as ExecResponse messages.
type execOutputWriter struct {
	send   *lockedSender
	stderr bool
}

func (w *execOutputWriter) Write(p []byte) (int, error) {
	// Send serializes the message before returning, so p is not retained.
	resp := &api.ExecResponse{Stdout: p}
	if w.stderr {
		resp = &api.ExecResponse{Stderr: p}
	}
	if err := w.send.Send(resp); err != nil {
		return 0, err
	}
	return len(p), nil
}

// execStdinAdapter reads stdin data from an exec stream and forwards
// terminal resize requests to resize.
type execStdinAdapter struct {
	stream api.ContainerService_ExecContainerServer
	resize chan usecase.TerminalSize
	buf    []byte
}

func (a *execStdinAdapter) Read(p []byte) (int, error) {
	for len(a.buf) == 0 {
		req, err := a.stream.Recv()
		if err != nil {
			return 0, err
		}
		switch data := req.Data.(type) {
		case *api.ExecRequest_Stdin:
			a.buf = data.Stdin
		case *api.ExecRequest_Resize:
			a.pushResize(toTerminalSize(data.Resize))
		}
	}

	n := copy(p, a.buf)
	a.buf = a.buf[n:]
	return n, nil
}

// pushResize delivers size without blocking, replacing a pending request
// that has not been handled yet since only the latest size matters.
func (a *execStdinAdapter) pushResize(size usecase.TerminalSize) {
	select {
	case a.resize <- size:
		return
	default:
	}
	select {
	case <-a.resize:
	default:
	}
	select {
	case a.resize <- size:
	default:
	}
}

func (s *GRPCServer) ContainerLogs(req *api.ContainerLogsRequest, stream api.ContainerService_ContainerLogsServer) error {
	return s.Usecase.ContainerLogs(stream.Context(), req.ContainerId, req.Follow, &logsWriter{stream: stream})
}

type logsWriter struct {
	stream api.ContainerService_ContainerLogsServer
}

func (w *logsWriter) Write(p []byte) (int, error) {
	for sent := 0; sent < len(p); {
		n := min(len(p)-sent, streamChunkSize)
		if err := w.stream.Send(&api.ContainerLogsResponse{Data: p[sent : sent+n]}); err != nil {
			return sent, err
		}
		sent += n
	}
	return len(p), nil
}
