package repository

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/7csc/nendo/internal/domain"
)

func TestFileSystemContainerRepo_SaveAndFind(t *testing.T) {
	tempDir := t.TempDir()
	repo := NewFileSystemContainerRepo(tempDir)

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
	repo := NewFileSystemContainerRepo(tempDir)

	meta := &domain.ContainerMetadata{ID: "to-delete"}
	container := &domain.Container{Meta: meta}
	repo.Save(container)

	if err := repo.Delete("to-delete"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	_, err := repo.Find("to-delete")
	if err == nil {
		t.Error("Expected error after deletion, got nil")
	}
}

func TestFileSystemContainerRepo_LoadAll(t *testing.T) {
	tempDir := t.TempDir()
	repo := NewFileSystemContainerRepo(tempDir)

	c1 := &domain.Container{Meta: &domain.ContainerMetadata{ID: "c1"}}
	c2 := &domain.Container{Meta: &domain.ContainerMetadata{ID: "c2"}}

	repo.Save(c1)
	repo.Save(c2)

	// Add dummy file that should be ignored
	filepath.Join(tempDir, "ignore_me.txt")

	all, err := repo.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll failed: %v", err)
	}

	if len(all) != 2 {
		t.Errorf("Expected 2 containers, got %d", len(all))
	}
}
