//go:build linux

package main

import (
	"log/slog"
	"net"
	"os"
	"os/signal"
	"runtime"
	"syscall"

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
)

func init() {
	if len(os.Args) > 1 && os.Args[1] == "init" {
		runtime.GOMAXPROCS(1)
		runtime.LockOSThread()

		libcontainer.Init()
	}
}

func main() {
	opts := &slog.HandlerOptions{
		Level: slog.LevelDebug,
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, opts))
	slog.SetDefault(logger)

	slog.Info("Starting daemon...")

	// ToDo: If it's not safe, rewrite it.
	os.MkdirAll(imagesDir, 0755)
	os.MkdirAll(rootDir+"/containers", 0755)

	iRepo := repository.NewLocalImageRepo(imagesDir, &repository.CraneRegistryClient{})
	cRepo := repository.NewFileSystemContainerRepo(containersDir)

	factory := &usecase.LibcontainerFactory{StateDir: containersDir}
	uc, err := usecase.NewContainerUsecase(cRepo, iRepo, factory, containersDir)
	if err != nil {
		slog.Error("Failed to create container usecase", "error", err)
		os.Exit(1)
	}

	if err := os.RemoveAll(sockAddr); err != nil {
		slog.Error("Failed to remove socket", "error", err)
		os.Exit(1)
	}

	lis, err := net.Listen("unix", sockAddr)
	if err != nil {
		slog.Error("Failed to listen unix socket", "error", err)
		os.Exit(1)
	}

	if err := os.Chmod(sockAddr, 0666); err != nil {
		slog.Error("Failed to chmod socket", "error", err)
		os.Exit(1)
	}

	s := grpc.NewServer()
	srv := &server.GRPCServer{Usecase: uc}
	api.RegisterContainerServiceServer(s, srv)

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		slog.Info("Shutting down...")
		s.GracefulStop()
	}()

	slog.Info("Server started", "address", sockAddr)
	if err := s.Serve(lis); err != nil {
		slog.Error("Failed to serve", "error", err)
		os.Exit(1)
	}
}
