package usecase

import (
	"context"
	"io"

	"github.com/7csc/nendo/internal/domain"
	"github.com/opencontainers/runc/libcontainer"
	"github.com/opencontainers/runc/libcontainer/configs"
)

// Define Usecase for ContainerManagement
type ContainerService interface {
	PullImage(ctx context.Context, name string, onProgress func(int64, int64)) error
	RunContainer(ctx context.Context, id, imageName string, command []string, outputWriter io.Writer) error
	StopContainer(ctx context.Context, id string) error
	RemoveContainer(ctx context.Context, id string) error
	ListContainers(ctx context.Context) []*domain.ContainerMetadata
	ExecContainer(ctx context.Context, id string, command []string, stdin io.Reader, stdout, stderr io.Writer) error
}

// Abstracting the "Create" and "Load" of libcontainer.Container
type ContainerFactory interface {
	Create(id string, config *configs.Config) (domain.ContainerInstance, error)
	Load(id string) (domain.ContainerInstance, error)
}

// LibcontainerFactory is the default implementation using the libcontainer package.
type LibcontainerFactory struct {
	StateDir string
}

func (f *LibcontainerFactory) Create(id string, config *configs.Config) (domain.ContainerInstance, error) {
	return libcontainer.Create(f.StateDir, id, config)
}

func (f *LibcontainerFactory) Load(id string) (domain.ContainerInstance, error) {
	return libcontainer.Load(f.StateDir, id)
}
