package repository

import (
	"archive/tar"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/7csc/nendo/internal/utils"
	"github.com/google/go-containerregistry/pkg/crane"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

type RegistryClient interface {
	Pull(src string, options ...crane.Option) (v1.Image, error)
	Export(img v1.Image, w io.Writer) error
}

// CraneRegistryClient is the default implementation using google/go-containerregistry.
type CraneRegistryClient struct{}

func (c *CraneRegistryClient) Pull(src string, options ...crane.Option) (v1.Image, error) {
	return crane.Pull(src, options...)
}

func (c *CraneRegistryClient) Export(img v1.Image, w io.Writer) error {
	return crane.Export(img, w)
}

type LocalImageRepo struct {
	baseDir string
	client  RegistryClient
}

func NewLocalImageRepo(baseDir string, client RegistryClient) *LocalImageRepo {
	return &LocalImageRepo{
		baseDir: baseDir,
		client:  client,
	}
}

func (r *LocalImageRepo) Pull(imageName string, onProgress func(int64, int64)) error {
	slog.Info("Pulling image", "image", imageName)
	_, err := name.ParseReference(imageName)
	if err != nil {
		return err
	}
	pTransport := &utils.ProgressTransport{
		Base:       http.DefaultTransport,
		OnProgress: onProgress,
	}

	img, err := r.client.Pull(imageName, crane.WithTransport(pTransport))
	if err != nil {
		return fmt.Errorf("failed to pull image %s: %v", imageName, err)
	}

	path, _ := r.resolvePath(imageName)
	if err := os.MkdirAll(path, 0755); err != nil {
		return err
	}

	if err := unpackImage(r.client, img, path); err != nil {
		return err
	}
	return nil
}

func (r *LocalImageRepo) GetRootfsPath(imageName string) (string, error) {
	path, _ := r.resolvePath(imageName)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return "", fmt.Errorf("image %s not found", imageName)
	}
	return path, nil
}

func (r *LocalImageRepo) resolvePath(imageName string) (string, string) {
	safeName := strings.ReplaceAll(imageName, "/", "_")
	safeName = strings.ReplaceAll(safeName, ":", "_")
	return filepath.Join(r.baseDir, safeName, "rootfs"), safeName
}

func unpackImage(client RegistryClient, img v1.Image, dest string) error {
	// Enable writting to Write to be read as Reader
	pr, pw := io.Pipe()

	// crane.Export is a blocking operation,
	// so execute it in separated goroutine and feed it into the Writer
	go func() {
		defer pw.Close()
		// Write the contents of img to pw as tar stream
		// Export outputs the image by flattening its layers
		if err := client.Export(img, pw); err != nil {
			pw.CloseWithError(err)
		}
	}()

	// Read as a tar file from PipeReader
	tr := tar.NewReader(pr)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		target := filepath.Join(dest, header.Name)

		if !strings.HasPrefix(target, filepath.Clean(dest)+string(os.PathSeparator)) {
			continue
		}

		switch header.Typeflag {
		case tar.TypeDir:
			os.MkdirAll(target, 0755)
		case tar.TypeReg:
			f, err := os.OpenFile(target, os.O_CREATE|os.O_RDWR, os.FileMode(header.Mode))
			if err == nil {
				io.Copy(f, tr)
				f.Close()
			}
		case tar.TypeSymlink:
			os.Symlink(header.Linkname, target)
		}
	}
	return nil
}
