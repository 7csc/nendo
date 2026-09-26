//go:build linux

package usecase

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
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
	ListFunc         func() []*domain.Container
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
func (m *MockContainerRepository) List() []*domain.Container {
	if m.ListFunc != nil {
		return m.ListFunc()
	}
	return nil
}
func (m *MockContainerRepository) Find(id string) (*domain.Container, error) {
	if m.FindFunc != nil {
		return m.FindFunc(id)
	}
	return nil, errors.New("not found")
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

// MockLibcontainerContainer
type MockLibcontainerContainer struct {
	StatusFunc  func() (libcontainer.Status, error)
	RunFunc     func(process *libcontainer.Process) error
	DestroyFunc func() error
	SignalFunc  func(s os.Signal) error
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

// signalledContainer is running until it receives one of stopSignals.
type signalledContainer struct {
	MockLibcontainerContainer

	mu          sync.Mutex
	stopSignals []os.Signal
	received    []os.Signal
	stopped     bool
}

func newSignalledContainer(stopSignals ...os.Signal) *signalledContainer {
	c := &signalledContainer{stopSignals: stopSignals}
	c.SignalFunc = func(s os.Signal) error {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.received = append(c.received, s)
		for _, stop := range c.stopSignals {
			if s == stop {
				c.stopped = true
			}
		}
		return nil
	}
	c.StatusFunc = func() (libcontainer.Status, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.stopped {
			return libcontainer.Stopped, nil
		}
		return libcontainer.Running, nil
	}
	return c
}

func (c *signalledContainer) Received() []os.Signal {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]os.Signal(nil), c.received...)
}

func repoWith(c *domain.Container, updateStatus func(id, status string) error) *MockContainerRepository {
	return &MockContainerRepository{
		FindFunc: func(id string) (*domain.Container, error) {
			if id != c.Meta.ID {
				return nil, errors.New("not found")
			}
			return c, nil
		},
		UpdateStatusFunc: updateStatus,
	}
}

func TestContainerUsecase_RunContainer_Success(t *testing.T) {
	var saved *domain.Container
	statusCh := make(chan string, 1)
	mockCRepo := &MockContainerRepository{
		SaveFunc: func(c *domain.Container) error {
			saved = c
			return nil
		},
		UpdateStatusFunc: func(id, status string) error {
			statusCh <- status
			return nil
		},
	}

	mockIRepo := &MockImageRepository{
		GetRootfsPathFunc: func(imageName string) (string, error) {
			return "/tmp/rootfs", nil
		},
	}

	mockFactory := &MockContainerFactory{
		CreateFunc: func(id string, config *configs.Config) (domain.ContainerInstance, error) {
			return &MockLibcontainerContainer{}, nil
		},
	}

	// We create a temp dir for stateDir because logs are created there
	tempDir := t.TempDir()
	// Create id dir inside
	os.MkdirAll(filepath.Join(tempDir, "testconfig01"), 0755)

	uc, _ := NewContainerUsecase(mockCRepo, mockIRepo, mockFactory, tempDir)

	var output bytes.Buffer
	err := uc.RunContainer(context.Background(), "testconfig01", "alpine", []string{"echo", "hello"}, &output)
	if err != nil {
		t.Fatalf("RunContainer failed: %v", err)
	}

	if saved == nil {
		t.Fatal("Expected container to be saved")
	}
	if saved.Meta.Status != domain.StatusRunning {
		t.Errorf("Expected status %s, got %s", domain.StatusRunning, saved.Meta.Status)
	}
	if saved.Meta.Command != "echo hello" {
		t.Errorf("Expected command %q, got %q", "echo hello", saved.Meta.Command)
	}

	// The mock process exits immediately.
	select {
	case status := <-statusCh:
		if status != domain.StatusStopped {
			t.Errorf("Expected status %s after exit, got %s", domain.StatusStopped, status)
		}
	case <-time.After(5 * time.Second):
		t.Error("Status was not updated after the container exited")
	}
}

func TestContainerUsecase_RunContainer_EmptyCommand(t *testing.T) {
	uc, _ := NewContainerUsecase(&MockContainerRepository{}, nil, nil, "")
	if err := uc.RunContainer(context.Background(), "c1", "alpine", nil, io.Discard); err == nil {
		t.Error("Expected error, got nil")
	}
}

func TestContainerUsecase_RunContainer_ImageNotFound(t *testing.T) {
	mockCRepo := &MockContainerRepository{}
	mockIRepo := &MockImageRepository{
		GetRootfsPathFunc: func(imageName string) (string, error) {
			return "", errors.New("image not found")
		},
	}
	mockFactory := &MockContainerFactory{}

	uc, _ := NewContainerUsecase(mockCRepo, mockIRepo, mockFactory, "/tmp")

	err := uc.RunContainer(context.Background(), "test-id", "invalid-image", []string{"ls"}, io.Discard)
	if err == nil {
		t.Fatal("Expected error, got nil")
	}
	if !strings.Contains(err.Error(), "image not found") {
		t.Errorf("Expected 'image not found' error, got %v", err)
	}
}

func TestContainerUsecase_RunContainer_SaveFailureDestroys(t *testing.T) {
	destroyed := false
	mockCRepo := &MockContainerRepository{
		SaveFunc: func(c *domain.Container) error {
			return errors.New("disk full")
		},
	}
	mockIRepo := &MockImageRepository{
		GetRootfsPathFunc: func(imageName string) (string, error) {
			return "/tmp/rootfs", nil
		},
	}
	mockFactory := &MockContainerFactory{
		CreateFunc: func(id string, config *configs.Config) (domain.ContainerInstance, error) {
			return &MockLibcontainerContainer{
				DestroyFunc: func() error {
					destroyed = true
					return nil
				},
			}, nil
		},
	}
	tempDir := t.TempDir()
	os.MkdirAll(filepath.Join(tempDir, "c1"), 0755)

	uc, _ := NewContainerUsecase(mockCRepo, mockIRepo, mockFactory, tempDir)
	if err := uc.RunContainer(context.Background(), "c1", "alpine", []string{"ls"}, io.Discard); err == nil {
		t.Fatal("Expected error, got nil")
	}
	if !destroyed {
		t.Error("Expected the container to be destroyed")
	}
}

func TestContainerUsecase_StopContainer(t *testing.T) {
	mockContainer := newSignalledContainer(syscall.SIGTERM)

	var updated string
	mockCRepo := repoWith(
		&domain.Container{Meta: &domain.ContainerMetadata{ID: "test-id"}, Instance: mockContainer},
		func(id, status string) error {
			updated = status
			return nil
		},
	)

	uc, _ := NewContainerUsecase(mockCRepo, nil, nil, "")
	err := uc.StopContainer(context.Background(), "test-id")
	if err != nil {
		t.Errorf("StopContainer failed: %v", err)
	}
	if updated != domain.StatusStopped {
		t.Errorf("Expected status %s, got %q", domain.StatusStopped, updated)
	}
	if got := mockContainer.Received(); len(got) != 1 || got[0] != syscall.SIGTERM {
		t.Errorf("Expected only SIGTERM, got %v", got)
	}
}

func TestContainerUsecase_StopContainer_KillsAfterTimeout(t *testing.T) {
	// The container ignores SIGTERM.
	mockContainer := newSignalledContainer(syscall.SIGKILL)
	mockCRepo := repoWith(
		&domain.Container{Meta: &domain.ContainerMetadata{ID: "test-id"}, Instance: mockContainer},
		nil,
	)

	uc, _ := NewContainerUsecase(mockCRepo, nil, nil, "")
	uc.stopTimeout = 50 * time.Millisecond
	if err := uc.StopContainer(context.Background(), "test-id"); err != nil {
		t.Fatalf("StopContainer failed: %v", err)
	}
	got := mockContainer.Received()
	if len(got) != 2 || got[0] != syscall.SIGTERM || got[1] != syscall.SIGKILL {
		t.Errorf("Expected SIGTERM then SIGKILL, got %v", got)
	}
}

func TestContainerUsecase_StopContainer_NotRunning(t *testing.T) {
	signalled := false
	mockCRepo := repoWith(&domain.Container{
		Meta: &domain.ContainerMetadata{ID: "test-id"},
		Instance: &MockLibcontainerContainer{
			SignalFunc: func(s os.Signal) error {
				signalled = true
				return nil
			},
		},
	}, nil)

	uc, _ := NewContainerUsecase(mockCRepo, nil, nil, "")
	if err := uc.StopContainer(context.Background(), "test-id"); err == nil {
		t.Error("Expected error, got nil")
	}
	if signalled {
		t.Error("A stopped container must not be signalled")
	}
}

func TestContainerUsecase_RemoveContainer(t *testing.T) {
	destroyed, deleted := false, false
	mockCRepo := repoWith(&domain.Container{
		Meta: &domain.ContainerMetadata{ID: "c1"},
		Instance: &MockLibcontainerContainer{
			DestroyFunc: func() error {
				destroyed = true
				return nil
			},
		},
	}, nil)
	mockCRepo.DeleteFunc = func(id string) error {
		deleted = true
		return nil
	}

	uc, _ := NewContainerUsecase(mockCRepo, nil, nil, "")
	if err := uc.RemoveContainer(context.Background(), "c1"); err != nil {
		t.Fatalf("RemoveContainer failed: %v", err)
	}
	if !destroyed || !deleted {
		t.Errorf("Expected destroy and delete, got destroyed=%v deleted=%v", destroyed, deleted)
	}
}

func TestContainerUsecase_RemoveContainer_Running(t *testing.T) {
	mockCRepo := repoWith(&domain.Container{
		Meta:     &domain.ContainerMetadata{ID: "c1"},
		Instance: newSignalledContainer(),
	}, nil)
	mockCRepo.DeleteFunc = func(id string) error {
		t.Error("A running container must not be deleted")
		return nil
	}

	uc, _ := NewContainerUsecase(mockCRepo, nil, nil, "")
	if err := uc.RemoveContainer(context.Background(), "c1"); err == nil {
		t.Error("Expected error, got nil")
	}
}

func TestContainerUsecase_ListContainers(t *testing.T) {
	now := time.Now()
	mockCRepo := &MockContainerRepository{
		ListFunc: func() []*domain.Container {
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
				{
					// State could not be restored.
					Meta: &domain.ContainerMetadata{ID: "c3", CreatedAt: now, Status: domain.StatusStopped},
				},
			}
		},
	}

	uc, _ := NewContainerUsecase(mockCRepo, nil, nil, "")
	result := uc.ListContainers(context.Background())

	if len(result) != 3 {
		t.Fatalf("Expected 3 containers, got %d", len(result))
	}
	for i, want := range []string{"running", "stopped", "stopped"} {
		if result[i].Status != want {
			t.Errorf("Expected %s status %s, got %s", result[i].ID, want, result[i].Status)
		}
	}
}

func TestContainerUsecase_ContainerLogs(t *testing.T) {
	tempDir := t.TempDir()
	logPath := filepath.Join(tempDir, "c1", logFileName)
	os.MkdirAll(filepath.Dir(logPath), 0755)
	if err := os.WriteFile(logPath, []byte("first\n"), 0644); err != nil {
		t.Fatal(err)
	}

	calls := 0
	instance := &MockLibcontainerContainer{
		StatusFunc: func() (libcontainer.Status, error) {
			calls++
			if calls == 1 {
				return libcontainer.Running, nil
			}
			// Output written right before the container stopped.
			f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			f.WriteString("second\n")
			f.Close()
			return libcontainer.Stopped, nil
		},
	}
	mockCRepo := repoWith(&domain.Container{Meta: &domain.ContainerMetadata{ID: "c1"}, Instance: instance}, nil)
	uc, _ := NewContainerUsecase(mockCRepo, nil, nil, tempDir)

	var out bytes.Buffer
	if err := uc.ContainerLogs(context.Background(), "c1", false, &out); err != nil {
		t.Fatalf("ContainerLogs failed: %v", err)
	}
	if out.String() != "first\n" {
		t.Errorf("Unexpected logs: %q", out.String())
	}

	out.Reset()
	if err := uc.ContainerLogs(context.Background(), "c1", true, &out); err != nil {
		t.Fatalf("ContainerLogs with follow failed: %v", err)
	}
	if out.String() != "first\nsecond\n" {
		t.Errorf("Unexpected followed logs: %q", out.String())
	}

	if err := uc.ContainerLogs(context.Background(), "missing", false, &out); err == nil {
		t.Error("Expected error for unknown container, got nil")
	}
}

type failingWriter struct {
	writes int
}

func (f *failingWriter) Write(p []byte) (int, error) {
	f.writes++
	return 0, io.ErrClosedPipe
}

func TestDetachableWriter(t *testing.T) {
	target := &failingWriter{}
	w := &detachableWriter{w: target}

	for i := 0; i < 3; i++ {
		n, err := w.Write([]byte("data"))
		if n != 4 || err != nil {
			t.Fatalf("Write returned (%d, %v), want (4, nil)", n, err)
		}
	}
	if target.writes != 1 {
		t.Errorf("Expected the failing writer to be detached after 1 write, got %d writes", target.writes)
	}

	if n, err := (&detachableWriter{}).Write([]byte("data")); n != 4 || err != nil {
		t.Errorf("Write to nil writer returned (%d, %v), want (4, nil)", n, err)
	}
}
