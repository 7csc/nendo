package repository

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/7csc/nendo/internal/domain"
)

type mockLoader struct {
	LoadFunc func(id string) (domain.ContainerInstance, error)
}

func (m *mockLoader) Load(id string) (domain.ContainerInstance, error) {
	return m.LoadFunc(id)
}

func TestFileSystemContainerRepo_SaveAndFind(t *testing.T) {
	tempDir := t.TempDir()
	repo := NewFileSystemContainerRepo(tempDir, nil)

	meta := &domain.ContainerMetadata{
		ID:        "test-container",
		Image:     "alpine",
		Status:    "created",
		CreatedAt: time.Now(),
	}
	container := &domain.Container{
		Meta: meta,
	}

	// Save
	if err := repo.Save(container); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	// Find
	found, err := repo.Find("test-container")
	if err != nil {
		t.Fatalf("Find failed: %v", err)
	}

	if found.Meta.ID != meta.ID {
		t.Errorf("Expected ID %s, got %s", meta.ID, found.Meta.ID)
	}
	if found.Meta.Image != meta.Image {
		t.Errorf("Expected Image %s, got %s", meta.Image, found.Meta.Image)
	}
}

func TestFileSystemContainerRepo_Delete(t *testing.T) {
	tempDir := t.TempDir()
	repo := NewFileSystemContainerRepo(tempDir, nil)

	meta := &domain.ContainerMetadata{ID: "to-delete"}
	container := &domain.Container{Meta: meta}
	if err := repo.Save(container); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	if err := repo.Delete("to-delete"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	_, err := repo.Find("to-delete")
	if err == nil {
		t.Error("Expected error after deletion, got nil")
	}
	if _, err := os.Stat(filepath.Join(tempDir, "to-delete")); !os.IsNotExist(err) {
		t.Errorf("Expected container directory to be removed, got %v", err)
	}
}

func TestFileSystemContainerRepo_LoadAll(t *testing.T) {
	tempDir := t.TempDir()
	repo := NewFileSystemContainerRepo(tempDir, nil)

	c1 := &domain.Container{Meta: &domain.ContainerMetadata{ID: "c1"}}
	c2 := &domain.Container{Meta: &domain.ContainerMetadata{ID: "c2"}}

	repo.Save(c1)
	repo.Save(c2)

	// Add entries that should be ignored
	if err := os.WriteFile(filepath.Join(tempDir, "ignore_me.txt"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(tempDir, "no-meta"), 0755); err != nil {
		t.Fatal(err)
	}

	// Load from a fresh repository to make sure the state comes from disk.
	all, err := NewFileSystemContainerRepo(tempDir, nil).LoadAll()
	if err != nil {
		t.Fatalf("LoadAll failed: %v", err)
	}

	if len(all) != 2 {
		t.Errorf("Expected 2 containers, got %d", len(all))
	}
}

func TestFileSystemContainerRepo_LoadAll_LoaderFailure(t *testing.T) {
	tempDir := t.TempDir()
	if err := NewFileSystemContainerRepo(tempDir, nil).Save(&domain.Container{
		Meta: &domain.ContainerMetadata{ID: "broken", Status: domain.StatusRunning},
	}); err != nil {
		t.Fatal(err)
	}

	repo := NewFileSystemContainerRepo(tempDir, &mockLoader{
		LoadFunc: func(id string) (domain.ContainerInstance, error) {
			return nil, errors.New("no state")
		},
	})
	all, err := repo.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll failed: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("Expected 1 container, got %d", len(all))
	}
	if all[0].Instance != nil {
		t.Errorf("Expected nil instance, got %#v", all[0].Instance)
	}
	if all[0].Meta.Status != domain.StatusStopped {
		t.Errorf("Expected status %s, got %s", domain.StatusStopped, all[0].Meta.Status)
	}
}

func TestFileSystemContainerRepo_ListReturnsCopies(t *testing.T) {
	repo := NewFileSystemContainerRepo(t.TempDir(), nil)
	now := time.Now()
	repo.Save(&domain.Container{Meta: &domain.ContainerMetadata{ID: "second", CreatedAt: now}})
	repo.Save(&domain.Container{Meta: &domain.ContainerMetadata{ID: "first", CreatedAt: now.Add(-time.Minute)}})

	list := repo.List()
	if len(list) != 2 {
		t.Fatalf("Expected 2 containers, got %d", len(list))
	}
	if list[0].Meta.ID != "first" || list[1].Meta.ID != "second" {
		t.Errorf("Expected containers sorted by creation time, got %s, %s", list[0].Meta.ID, list[1].Meta.ID)
	}

	list[0].Meta.Status = "modified"
	found, _ := repo.Find("first")
	if found.Meta.Status == "modified" {
		t.Error("Modifying the listed metadata changed the repository state")
	}
}

func TestFileSystemContainerRepo_UpdateStatus(t *testing.T) {
	tempDir := t.TempDir()
	repo := NewFileSystemContainerRepo(tempDir, nil)
	repo.Save(&domain.Container{Meta: &domain.ContainerMetadata{ID: "c1", Status: domain.StatusRunning}})

	if err := repo.UpdateStatus("c1", domain.StatusStopped); err != nil {
		t.Fatalf("UpdateStatus failed: %v", err)
	}

	all, err := NewFileSystemContainerRepo(tempDir, nil).LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Meta.Status != domain.StatusStopped {
		t.Errorf("Expected persisted status %s, got %+v", domain.StatusStopped, all[0].Meta)
	}
	if all[0].Meta.UpdatedAt.IsZero() {
		t.Error("Expected UpdatedAt to be set")
	}

	if err := repo.UpdateStatus("missing", domain.StatusStopped); err == nil {
		t.Error("Expected error for unknown container, got nil")
	}
}
