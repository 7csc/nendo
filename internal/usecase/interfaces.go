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
	// ExecContainer runs a process in a running container and returns its exit code.
	ExecContainer(ctx context.Context, id string, opts ExecOptions) (int, error)
	// ContainerLogs writes the output of a container to w. With follow, it
	// keeps writing new output until the container stops or ctx is done.
	ContainerLogs(ctx context.Context, id string, follow bool, w io.Writer) error
}

// TerminalSize is the size of a terminal in characters.
type TerminalSize struct {
	Rows uint16
	Cols uint16
}

// ExecOptions configures a process started by ExecContainer.
type ExecOptions struct {
	Command []string
	// Tty allocates a pseudo terminal. Stdout then carries both output streams.
	Tty bool
	// Size is the initial terminal size. Ignored unless Tty is set.
	Size TerminalSize
	// Resize delivers terminal size changes. Ignored unless Tty is set.
	Resize <-chan TerminalSize

	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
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

// Create and Load return an untyped nil on error: wrapping a nil
// *libcontainer.Container would yield a non-nil ContainerInstance.
func (f *LibcontainerFactory) Create(id string, config *configs.Config) (domain.ContainerInstance, error) {
	c, err := libcontainer.Create(f.StateDir, id, config)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (f *LibcontainerFactory) Load(id string) (domain.ContainerInstance, error) {
	c, err := libcontainer.Load(f.StateDir, id)
	if err != nil {
		return nil, err
	}
	return c, nil
}
