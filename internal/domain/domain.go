package domain

import (
	"os"
	"time"

	"github.com/opencontainers/runc/libcontainer"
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
	LoadAll() ([]*Container, error)
	Find(id string) (*Container, error)
	Delete(id string) error
	UpdateStatus(id, status string) error
}

// Image Management Interface
type ImageRepository interface {
	Pull(imageName string, onProgress func(current, total int64)) error
	GetRootfsPath(imageName string) (string, error)
}
