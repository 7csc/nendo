package usecase

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/7csc/nendo/internal/domain"
	"github.com/opencontainers/runc/libcontainer"
	"github.com/opencontainers/runc/libcontainer/configs"
)

// MockContainerRepository
type MockContainerRepository struct {
	SaveFunc         func(c *domain.Container) error
	LoadAllFunc      func() ([]*domain.Container, error)
	FindFunc         func(id string) (*domain.Container, error)
	DeleteFunc       func(id string) error
	UpdateStatusFunc func(id, status string) error
}

func (m *MockContainerRepository) Save(c *domain.Container) error {
	if m.SaveFunc != nil {
		return m.SaveFunc(c)
	}
	return nil
}
func (m *MockContainerRepository) LoadAll() ([]*domain.Container, error) {
	if m.LoadAllFunc != nil {
		return m.LoadAllFunc()
	}
	return nil, nil
}
func (m *MockContainerRepository) Find(id string) (*domain.Container, error) {
	if m.FindFunc != nil {
		return m.FindFunc(id)
	}
	return nil, nil // Or return error?
}
func (m *MockContainerRepository) Delete(id string) error {
	if m.DeleteFunc != nil {
		return m.DeleteFunc(id)
	}
	return nil
}
func (m *MockContainerRepository) UpdateStatus(id, status string) error {
	if m.UpdateStatusFunc != nil {
		return m.UpdateStatusFunc(id, status)
	}
	return nil
}

// MockImageRepository
type MockImageRepository struct {
	PullFunc          func(imageName string, onProgress func(int64, int64)) error
	GetRootfsPathFunc func(imageName string) (string, error)
}

func (m *MockImageRepository) Pull(imageName string, onProgress func(int64, int64)) error {
	return m.PullFunc(imageName, onProgress)
}
func (m *MockImageRepository) GetRootfsPath(imageName string) (string, error) {
	return m.GetRootfsPathFunc(imageName)
}

// MockContainerFactory
type MockContainerFactory struct {
	CreateFunc func(id string, config *configs.Config) (domain.ContainerInstance, error)
	LoadFunc   func(id string) (domain.ContainerInstance, error)
}

func (m *MockContainerFactory) Create(id string, config *configs.Config) (domain.ContainerInstance, error) {
	return m.CreateFunc(id, config)
}
func (m *MockContainerFactory) Load(id string) (domain.ContainerInstance, error) {
	return m.LoadFunc(id)
}
func (m *MockContainerFactory) StateDir() string {
	return "/tmp/mock/state"
}

// MockLibcontainerContainer
type MockLibcontainerContainer struct {
	IDFunc        func() string
	StatusFunc    func() (libcontainer.Status, error)
	StateFunc     func() (*libcontainer.State, error)
	ConfigFunc    func() *configs.Config
	ProcessesFunc func() ([]int, error)
	StatsFunc     func() (*libcontainer.Stats, error)
	SetFunc       func(config configs.Config) error
	StartFunc     func(process *libcontainer.Process) error
	RunFunc       func(process *libcontainer.Process) error
	DestroyFunc   func() error
	SignalFunc    func(s os.Signal) error
	ExecFunc      func() error
}

func (m *MockLibcontainerContainer) Run(process *libcontainer.Process) error {
	if m.RunFunc != nil {
		return m.RunFunc(process)
	}
	return nil
}

func (m *MockLibcontainerContainer) Destroy() error {
	if m.DestroyFunc != nil {
		return m.DestroyFunc()
	}
	return nil
}

func (m *MockLibcontainerContainer) Signal(s os.Signal) error {
	if m.SignalFunc != nil {
		return m.SignalFunc(s)
	}
	return nil
}

func (m *MockLibcontainerContainer) Status() (libcontainer.Status, error) {
	if m.StatusFunc != nil {
		return m.StatusFunc()
	}
	return libcontainer.Stopped, nil
}

// Dummy implementation for methods not tested or needed to satisfy interface
func (m *MockLibcontainerContainer) ID() string                                { return "mock-id" }
func (m *MockLibcontainerContainer) Processes() ([]int, error)                 { return nil, nil }
func (m *MockLibcontainerContainer) Stats() (*libcontainer.Stats, error)       { return nil, nil }
func (m *MockLibcontainerContainer) Set(config configs.Config) error           { return nil }
func (m *MockLibcontainerContainer) Start(process *libcontainer.Process) error { return nil }
func (m *MockLibcontainerContainer) State() (*libcontainer.State, error)       { return nil, nil }
func (m *MockLibcontainerContainer) Config() *configs.Config                   { return nil }

func TestContainerUsecase_RunContainer_Success(t *testing.T) {
	mockCRepo := &MockContainerRepository{
		FindFunc: func(id string) (*domain.Container, error) {
			return nil, errors.New("not found")
		},
		SaveFunc: func(c *domain.Container) error {
			return nil
		},
		UpdateStatusFunc: func(id, status string) error {
			return nil
		},
	}

	mockIRepo := &MockImageRepository{
		GetRootfsPathFunc: func(imageName string) (string, error) {
			return "/tmp/rootfs", nil
		},
	}

	mockContainer := &MockLibcontainerContainer{
		RunFunc: func(process *libcontainer.Process) error {
			return nil
		},
		DestroyFunc: func() error {
			return nil
		},
	}

	mockFactory := &MockContainerFactory{
		CreateFunc: func(id string, config *configs.Config) (domain.ContainerInstance, error) {
			return mockContainer, nil
		},
	}

	// We create a temp dir for stateDir because logs are created there
	tempDir, err := os.MkdirTemp("", "test-state")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tempDir)
	// Create id dir inside
	os.MkdirAll(tempDir+"/testconfig01", 0755)

	uc, _ := NewContainerUsecase(mockCRepo, mockIRepo, mockFactory, tempDir)

	var output bytes.Buffer
	err = uc.RunContainer(context.Background(), "testconfig01", "alpine", []string{"ls"}, &output)
	if err != nil {
		t.Errorf("RunContainer failed: %v", err)
	}
}

func TestContainerUsecase_RunContainer_ImageNotFound(t *testing.T) {
	mockCRepo := &MockContainerRepository{
		FindFunc: func(id string) (*domain.Container, error) {
			return nil, errors.New("not found")
		},
	}
	mockIRepo := &MockImageRepository{
		GetRootfsPathFunc: func(imageName string) (string, error) {
			return "", errors.New("image not found")
		},
	}
	mockFactory := &MockContainerFactory{}

	uc, _ := NewContainerUsecase(mockCRepo, mockIRepo, mockFactory, "/tmp")

	err := uc.RunContainer(context.Background(), "test-id", "invalid-image", []string{"ls"}, io.Discard)
	if err == nil {
		t.Error("Expected error, got nil")
	}
	if !strings.Contains(err.Error(), "image not found") {
		t.Errorf("Expected 'image not found' error, got %v", err)
	}
}

func TestContainerUsecase_StopContainer(t *testing.T) {
	mockContainer := &MockLibcontainerContainer{
		SignalFunc: func(s os.Signal) error {
			return nil
		},
	}

	mockCRepo := &MockContainerRepository{
		FindFunc: func(id string) (*domain.Container, error) {
			return &domain.Container{
				Meta:     &domain.ContainerMetadata{ID: id},
				Instance: mockContainer,
			}, nil
		},
		UpdateStatusFunc: func(id, status string) error {
			if status != "stopped" {
				t.Errorf("Expected status stopped, got %s", status)
			}
			return nil
		},
	}

	uc, _ := NewContainerUsecase(mockCRepo, nil, nil, "")
	err := uc.StopContainer(context.Background(), "test-id")
	if err != nil {
		t.Errorf("StopContainer failed: %v", err)
	}
}

func TestContainerUsecase_ListContainers(t *testing.T) {
	now := time.Now()
	mockCRepo := &MockContainerRepository{
		LoadAllFunc: func() ([]*domain.Container, error) {
			return []*domain.Container{
				{
					Meta: &domain.ContainerMetadata{ID: "c1", CreatedAt: now},
					Instance: &MockLibcontainerContainer{
						StatusFunc: func() (libcontainer.Status, error) {
							return libcontainer.Running, nil
						},
					},
				},
				{
					Meta: &domain.ContainerMetadata{ID: "c2", CreatedAt: now},
					Instance: &MockLibcontainerContainer{
						StatusFunc: func() (libcontainer.Status, error) {
							return libcontainer.Stopped, nil
						},
					},
				},
			}, nil
		},
	}

	uc, _ := NewContainerUsecase(mockCRepo, nil, nil, "")
	result := uc.ListContainers(context.Background())

	if len(result) != 2 {
		t.Errorf("Expected 2 containers, got %d", len(result))
	}
	if result[0].Status != "running" {
		t.Errorf("Expected c1 status running, got %s", result[0].Status)
	}
	if result[1].Status != "stopped" {
		t.Errorf("Expected c2 status stopped, got %s", result[1].Status)
	}
}
