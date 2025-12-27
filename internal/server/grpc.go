package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/7csc/nendo/internal/api"
	"github.com/7csc/nendo/internal/usecase"
)

type GRPCServer struct {
	api.UnimplementedContainerServiceServer
	Usecase usecase.ContainerService
}

func (s *GRPCServer) PullImage(req *api.PullImageRequest, stream api.ContainerService_PullImageServer) error {
	onProgress := func(current, total int64) {
		stream.Send(&api.PullImageResponse{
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
	pr, pw := io.Pipe()

	err := s.Usecase.RunContainer(stream.Context(), req.ContainerId, req.ImageName, req.Command, pw)
	if err != nil {
		return err
	}

	if err := stream.Send(&api.RunContainerResponse{ContainerId: req.ContainerId}); err != nil {
		return err
	}

	buf := make([]byte, 1024)
	for {
		n, err := pr.Read(buf)
		if n > 0 {
			if sendErr := stream.Send(&api.RunContainerResponse{Output: string(buf[:n])}); sendErr != nil {
				return sendErr
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return err
		}
	}
	return nil
}

func (s *GRPCServer) RemoveContainer(ctx context.Context, req *api.RemoveContainerRequest) (*api.RemoveContainerResponse, error) {
	err := s.Usecase.RemoveContainer(ctx, req.ContainerId)
	if err != nil {
		return nil, err
	}
	return &api.RemoveContainerResponse{Message: "Remove"}, nil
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

	slog.Info("Exec requesting", "id", startInfo.ContainerId, "cmd", startInfo.Command)

	stdinReader := &execStdinAdapter{stream: stream}

	stdoutPr, stdoutPw := io.Pipe()
	stderrPr, stderrPw := io.Pipe()

	go s.streamOutput(stdoutPr, stderrPr, stream)

	err = s.Usecase.ExecContainer(
		stream.Context(),
		startInfo.ContainerId,
		startInfo.Command,
		stdinReader,
		stdoutPw,
		stderrPw,
	)

	stdoutPw.Close()
	stderrPw.Close()

	if err != nil {
		slog.Error("Exec failed", "error", err)
		return err
	}
	return nil
}

type execStdinAdapter struct {
	stream api.ContainerService_ExecContainerServer
	buf    []byte
}

func (a *execStdinAdapter) Read(p []byte) (int, error) {
	if len(a.buf) > 0 {
		n := copy(p, a.buf)
		a.buf = a.buf[n:]
		return n, nil
	}

	req, err := a.stream.Recv()
	if err != nil {
		return 0, err
	}

	data := req.GetStdin()
	if len(data) == 0 {
		return 0, nil
	}

	n := copy(p, data)
	if n < len(data) {
		a.buf = data[n:]
	}
	return n, nil
}

func (s *GRPCServer) streamOutput(stdout, stderr io.Reader, stream api.ContainerService_ExecContainerServer) {
	buf := make([]byte, 1024)
	for {
		n, err := stdout.Read(buf)
		if n > 0 {
			if sendErr := stream.Send(&api.ExecResponse{Stdout: buf[:n]}); sendErr != nil {
				return
			}
		}
		if err != nil {
			return
		}

	}
}
