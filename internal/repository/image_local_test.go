package repository

import (
	"archive/tar"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-containerregistry/pkg/crane"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

// MockRegistryClient
type MockRegistryClient struct {
	PullFunc   func(src string, options ...crane.Option) (v1.Image, error)
	ExportFunc func(img v1.Image, w io.Writer) error
}

func (m *MockRegistryClient) Pull(src string, options ...crane.Option) (v1.Image, error) {
	return m.PullFunc(src, options...)
}

func (m *MockRegistryClient) Export(img v1.Image, w io.Writer) error {
	return m.ExportFunc(img, w)
}

// MockImage (minimal implementation)
type MockImage struct {
	v1.Image
}

func TestLocalImageRepo_Pull(t *testing.T) {
	tempDir := t.TempDir()

	mockClient := &MockRegistryClient{
		PullFunc: func(src string, options ...crane.Option) (v1.Image, error) {
			return &MockImage{}, nil
		},
		ExportFunc: func(img v1.Image, w io.Writer) error {
			tw := tar.NewWriter(w)
			defer tw.Close()

			content := []byte("hello world")
			hdr := &tar.Header{
				Name: "hello.txt",
				Mode: 0644,
				Size: int64(len(content)),
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			if _, err := tw.Write(content); err != nil {
				return err
			}
			return nil
		},
	}

	repo := NewLocalImageRepo(tempDir, mockClient)

	err := repo.Pull("alpine:latest", nil)
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}

	targetFile := filepath.Join(tempDir, "alpine_latest", "rootfs", "hello.txt")
	content, err := os.ReadFile(targetFile)
	if err != nil {
		t.Fatalf("Failed to read unpacked file: %v", err)
	}
	if string(content) != "hello world" {
		t.Errorf("Unexpected content: %s", string(content))
	}
}

func TestLocalImageRepo_Pull_Fail(t *testing.T) {
	mockClient := &MockRegistryClient{
		PullFunc: func(src string, options ...crane.Option) (v1.Image, error) {
			return nil, errors.New("pull failed")
		},
	}

	repo := NewLocalImageRepo(os.TempDir(), mockClient)
	err := repo.Pull("invalid", nil)
	if err == nil {
		t.Error("Expected error, got nil")
	}
}

func TestLocalImageRepo_GetRootfsPath(t *testing.T) {
	tempDir := t.TempDir()
	mockClient := &MockRegistryClient{}
	repo := NewLocalImageRepo(tempDir, mockClient)

	imageName := "busybox"
	expectedPath := filepath.Join(tempDir, "busybox", "rootfs")
	os.MkdirAll(expectedPath, 0755)

	path, err := repo.GetRootfsPath(imageName)
	if err != nil {
		t.Fatalf("GetRootfsPath failed: %v", err)
	}
	if path != expectedPath {
		t.Errorf("Expected path %s, got %s", expectedPath, path)
	}
}
