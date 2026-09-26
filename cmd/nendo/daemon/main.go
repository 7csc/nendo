//go:build linux

package main

import (
	"log/slog"
	"net"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/7csc/nendo/internal/api"
	"github.com/7csc/nendo/internal/repository"
	"github.com/7csc/nendo/internal/server"
	"github.com/7csc/nendo/internal/usecase"
	"github.com/opencontainers/runc/libcontainer"
	_ "github.com/opencontainers/runc/libcontainer/nsenter"
	"google.golang.org/grpc"
)

const (
	rootDir       = "/var/lib/nendo"
	imagesDir     = rootDir + "/images"
	containersDir = rootDir + "/containers"
	sockAddr      = "/run/nendo.sock"

	// shutdownTimeout bounds how long to wait for in-flight RPCs, such as
	// attached `run` or `logs -f` streams, before closing them forcibly.
	shutdownTimeout = 5 * time.Second
)

func init() {
	if len(os.Args) > 1 && os.Args[1] == "init" {
		runtime.GOMAXPROCS(1)
		runtime.LockOSThread()

		libcontainer.Init()
	}
}

func fatal(msg string, err error) {
	slog.Error(msg, "error", err)
	os.Exit(1)
}

func main() {
	opts := &slog.HandlerOptions{
		Level: slog.LevelDebug,
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, opts))
	slog.SetDefault(logger)

	slog.Info("Starting daemon...")

	for _, dir := range []string{imagesDir, containersDir} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			fatal("Failed to create directory", err)
		}
	}

	iRepo := repository.NewLocalImageRepo(imagesDir, &repository.CraneRegistryClient{})
	factory := &usecase.LibcontainerFactory{StateDir: containersDir}
	cRepo := repository.NewFileSystemContainerRepo(containersDir, factory)

	uc, err := usecase.NewContainerUsecase(cRepo, iRepo, factory, containersDir)
	if err != nil {
		fatal("Failed to create container usecase", err)
	}

	if err := os.RemoveAll(sockAddr); err != nil {
		fatal("Failed to remove socket", err)
	}

	lis, err := net.Listen("unix", sockAddr)
	if err != nil {
		fatal("Failed to listen unix socket", err)
	}

	if err := os.Chmod(sockAddr, 0666); err != nil {
		fatal("Failed to chmod socket", err)
	}

	s := grpc.NewServer()
	srv := &server.GRPCServer{Usecase: uc}
	api.RegisterContainerServiceServer(s, srv)

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		slog.Info("Shutting down...")

		timer := time.AfterFunc(shutdownTimeout, func() {
			slog.Warn("Graceful shutdown timed out, closing remaining connections")
			s.Stop()
		})
		s.GracefulStop()
		timer.Stop()
	}()

	slog.Info("Server started", "address", sockAddr)
	if err := s.Serve(lis); err != nil {
		fatal("Failed to serve", err)
	}
}
