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

// tarEntry describes one entry of a fake image export.
type tarEntry struct {
	header  tar.Header
	content string
}

func file(name, content string, mode int64) tarEntry {
	return tarEntry{
		header:  tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: mode, Size: int64(len(content))},
		content: content,
	}
}

func dir(name string, mode int64) tarEntry {
	return tarEntry{header: tar.Header{Name: name, Typeflag: tar.TypeDir, Mode: mode}}
}

func symlink(name, target string) tarEntry {
	return tarEntry{header: tar.Header{Name: name, Typeflag: tar.TypeSymlink, Linkname: target, Mode: 0777}}
}

func hardlink(name, target string) tarEntry {
	return tarEntry{header: tar.Header{Name: name, Typeflag: tar.TypeLink, Linkname: target}}
}

func exportingClient(entries ...tarEntry) *MockRegistryClient {
	return &MockRegistryClient{
		PullFunc: func(src string, options ...crane.Option) (v1.Image, error) {
			return &MockImage{}, nil
		},
		ExportFunc: func(img v1.Image, w io.Writer) error {
			tw := tar.NewWriter(w)
			for _, e := range entries {
				if err := tw.WriteHeader(&e.header); err != nil {
					return err
				}
				if _, err := io.WriteString(tw, e.content); err != nil {
					return err
				}
			}
			return tw.Close()
		},
	}
}

func TestLocalImageRepo_Pull(t *testing.T) {
	tempDir := t.TempDir()
	repo := NewLocalImageRepo(tempDir, exportingClient(file("hello.txt", "hello world", 0644)))

	err := repo.Pull("alpine:latest", nil)
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}

	targetFile := filepath.Join(tempDir, "index.docker.io_library_alpine_latest", "rootfs", "hello.txt")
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

	repo := NewLocalImageRepo(t.TempDir(), mockClient)
	err := repo.Pull("invalid", nil)
	if err == nil {
		t.Error("Expected error, got nil")
	}
}

func TestLocalImageRepo_Pull_ExportFail(t *testing.T) {
	tempDir := t.TempDir()
	client := exportingClient()
	client.ExportFunc = func(img v1.Image, w io.Writer) error {
		return errors.New("export failed")
	}
	repo := NewLocalImageRepo(tempDir, client)

	if err := repo.Pull("alpine", nil); err == nil {
		t.Fatal("Expected error, got nil")
	}
	if _, err := repo.GetRootfsPath("alpine"); err == nil {
		t.Error("Expected no rootfs after a failed pull")
	}
}

func TestLocalImageRepo_Pull_Overwrite(t *testing.T) {
	tempDir := t.TempDir()
	if err := NewLocalImageRepo(tempDir, exportingClient(
		file("etc/config", "a much longer original content", 0644),
		file("etc/stale", "removed upstream", 0644),
	)).Pull("alpine", nil); err != nil {
		t.Fatalf("First pull failed: %v", err)
	}

	repo := NewLocalImageRepo(tempDir, exportingClient(file("etc/config", "short", 0644)))
	if err := repo.Pull("alpine", nil); err != nil {
		t.Fatalf("Second pull failed: %v", err)
	}

	rootfs, err := repo.GetRootfsPath("alpine")
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(rootfs, "etc", "config"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "short" {
		t.Errorf("Expected overwritten content %q, got %q", "short", content)
	}
	if _, err := os.Stat(filepath.Join(rootfs, "etc", "stale")); !os.IsNotExist(err) {
		t.Errorf("Expected stale file to be gone, got %v", err)
	}
}

func TestLocalImageRepo_Pull_Entries(t *testing.T) {
	tempDir := t.TempDir()
	repo := NewLocalImageRepo(tempDir, exportingClient(
		dir("tmp/", 01777),
		file("bin/tool", "#!/bin/sh", 0755),
		symlink("usr/bin/tool", "/bin/tool"),
		hardlink("bin/tool-link", "bin/tool"),
	))
	if err := repo.Pull("alpine", nil); err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	rootfs, _ := repo.GetRootfsPath("alpine")

	fi, err := os.Stat(filepath.Join(rootfs, "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSticky == 0 || fi.Mode().Perm() != 0777 {
		t.Errorf("Expected /tmp mode 1777, got %v", fi.Mode())
	}

	fi, err = os.Stat(filepath.Join(rootfs, "bin", "tool"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0755 {
		t.Errorf("Expected mode 0755, got %v", fi.Mode())
	}

	link, err := os.Readlink(filepath.Join(rootfs, "usr", "bin", "tool"))
	if err != nil || link != "/bin/tool" {
		t.Errorf("Expected symlink to /bin/tool, got %q (%v)", link, err)
	}

	content, err := os.ReadFile(filepath.Join(rootfs, "bin", "tool-link"))
	if err != nil || string(content) != "#!/bin/sh" {
		t.Errorf("Expected hard link content, got %q (%v)", content, err)
	}
}

func TestLocalImageRepo_Pull_NoEscape(t *testing.T) {
	tempDir := t.TempDir()
	outside := t.TempDir()

	repo := NewLocalImageRepo(tempDir, exportingClient(
		// An absolute symlink must be resolved inside the rootfs, not on the host.
		symlink("escape", outside),
		file("escape/pwned", "x", 0644),
		file("../../dotdot", "x", 0644),
	))
	if err := repo.Pull("alpine", nil); err != nil {
		t.Fatalf("Pull failed: %v", err)
	}

	if _, err := os.Stat(filepath.Join(outside, "pwned")); !os.IsNotExist(err) {
		t.Errorf("File was written outside of the rootfs: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tempDir, "dotdot")); !os.IsNotExist(err) {
		t.Errorf("File was written outside of the rootfs: %v", err)
	}

	rootfs, _ := repo.GetRootfsPath("alpine")
	if _, err := os.Stat(filepath.Join(rootfs, outside, "pwned")); err != nil {
		t.Errorf("Expected file to be confined to the rootfs: %v", err)
	}
}

func TestLocalImageRepo_GetRootfsPath(t *testing.T) {
	tempDir := t.TempDir()
	mockClient := &MockRegistryClient{}
	repo := NewLocalImageRepo(tempDir, mockClient)

	expectedPath := filepath.Join(tempDir, "index.docker.io_library_busybox_latest", "rootfs")
	os.MkdirAll(expectedPath, 0755)

	// Short and fully qualified names refer to the same image.
	for _, imageName := range []string{"busybox", "busybox:latest", "docker.io/library/busybox:latest"} {
		path, err := repo.GetRootfsPath(imageName)
		if err != nil {
			t.Fatalf("GetRootfsPath(%q) failed: %v", imageName, err)
		}
		if path != expectedPath {
			t.Errorf("GetRootfsPath(%q): expected path %s, got %s", imageName, expectedPath, path)
		}
	}

	if _, err := repo.GetRootfsPath("alpine"); err == nil {
		t.Error("Expected error for a missing image, got nil")
	}
	if _, err := repo.GetRootfsPath("Invalid Name"); err == nil {
		t.Error("Expected error for an invalid name, got nil")
	}
}
