package domain

import (
	"os"
	"time"

	"github.com/opencontainers/runc/libcontainer"
)

// Container statuses. These match the strings returned by libcontainer.Status.
const (
	StatusCreated = "created"
	StatusRunning = "running"
	StatusStopped = "stopped"
)

// Define the methoods possessed by libcontainer.Container
type ContainerInstance interface {
	Run(process *libcontainer.Process) error
	Destroy() error
	Signal(s os.Signal) error
	Status() (libcontainer.Status, error)
	// Add other methods if used
}

// Persistent Metadata
type ContainerMetadata struct {
	ID        string    `json:"id"`
	Image     string    `json:"image"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Command   string    `json:"command"`
}

// Domain Model
type Container struct {
	Meta     *ContainerMetadata
	Instance ContainerInstance
}

// Data Access Interface
type ContainerRepository interface {
	Save(c *Container) error
	// LoadAll restores every container from persistent storage.
	LoadAll() ([]*Container, error)
	// List returns a snapshot of the known containers. The returned
	// metadata are copies and may be modified freely by the caller.
	List() []*Container
	Find(id string) (*Container, error)
	Delete(id string) error
	UpdateStatus(id, status string) error
}

// Image Management Interface
type ImageRepository interface {
	Pull(imageName string, onProgress func(current, total int64)) error
	GetRootfsPath(imageName string) (string, error)
}
