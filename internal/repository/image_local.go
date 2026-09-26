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
	securejoin "github.com/cyphar/filepath-securejoin"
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
	rootfs, err := r.resolvePath(imageName)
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

	imageDir := filepath.Dir(rootfs)
	if err := os.MkdirAll(imageDir, 0755); err != nil {
		return err
	}

	// Unpack into a temporary directory first so that a failed or
	// re-executed pull never leaves a half-written rootfs behind.
	tmp, err := os.MkdirTemp(imageDir, "rootfs.tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.Chmod(tmp, 0755); err != nil {
		return err
	}

	if err := unpackImage(r.client, img, tmp); err != nil {
		return fmt.Errorf("failed to unpack image %s: %w", imageName, err)
	}

	old := rootfs + ".old"
	if err := os.RemoveAll(old); err != nil {
		return err
	}
	if err := os.Rename(rootfs, old); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(tmp, rootfs); err != nil {
		return err
	}
	return os.RemoveAll(old)
}

func (r *LocalImageRepo) GetRootfsPath(imageName string) (string, error) {
	path, err := r.resolvePath(imageName)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return "", fmt.Errorf("image %s not found", imageName)
	}
	return path, nil
}

var pathReplacer = strings.NewReplacer("/", "_", ":", "_", "@", "_")

// resolvePath returns the rootfs directory of imageName. The name is
// normalized first so that e.g. "alpine" and "alpine:latest" share a path.
func (r *LocalImageRepo) resolvePath(imageName string) (string, error) {
	ref, err := name.ParseReference(imageName)
	if err != nil {
		return "", fmt.Errorf("invalid image name %q: %w", imageName, err)
	}
	return filepath.Join(r.baseDir, pathReplacer.Replace(ref.Name()), "rootfs"), nil
}

func unpackImage(client RegistryClient, img v1.Image, dest string) error {
	// Enable writting to Write to be read as Reader
	pr, pw := io.Pipe()
	// Unblock the exporter if we stop reading early.
	defer pr.Close()

	// crane.Export is a blocking operation,
	// so execute it in separated goroutine and feed it into the Writer
	go func() {
		// Write the contents of img to pw as tar stream
		// Export outputs the image by flattening its layers
		pw.CloseWithError(client.Export(img, pw))
	}()

	// Read as a tar file from PipeReader
	tr := tar.NewReader(pr)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := extractEntry(dest, header, tr); err != nil {
			return fmt.Errorf("failed to extract %s: %w", header.Name, err)
		}
	}
}

// secureTarget resolves an archive path to a location inside root. Symlinks
// in the parent directories are resolved within root so that an image cannot
// redirect writes to the host; the final component is never followed.
func secureTarget(root, archivePath string) (string, error) {
	clean := filepath.Clean(string(os.PathSeparator) + archivePath)
	if clean == string(os.PathSeparator) {
		return root, nil
	}
	parent, err := securejoin.SecureJoin(root, filepath.Dir(clean))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(clean)), nil
}

func extractEntry(root string, header *tar.Header, r io.Reader) error {
	target, err := secureTarget(root, header.Name)
	if err != nil {
		return err
	}
	if target == root {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}

	switch header.Typeflag {
	case tar.TypeDir:
		if fi, err := os.Lstat(target); err == nil && !fi.IsDir() {
			if err := os.Remove(target); err != nil {
				return err
			}
		}
		if err := os.Mkdir(target, 0755); err != nil && !os.IsExist(err) {
			return err
		}
	case tar.TypeReg:
		if err := removeIfExists(target); err != nil {
			return err
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		if _, err := io.Copy(f, r); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	case tar.TypeSymlink:
		if err := removeIfExists(target); err != nil {
			return err
		}
		if err := os.Symlink(header.Linkname, target); err != nil {
			return err
		}
	case tar.TypeLink:
		source, err := secureTarget(root, header.Linkname)
		if err != nil {
			return err
		}
		if err := removeIfExists(target); err != nil {
			return err
		}
		// A hard link shares its inode with the source, whose metadata is already set.
		return os.Link(source, target)
	default:
		slog.Debug("Skipping unsupported tar entry", "name", header.Name, "type", header.Typeflag)
		return nil
	}
	return applyMetadata(target, header)
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// applyMetadata sets the ownership and permissions recorded in the archive.
func applyMetadata(target string, header *tar.Header) error {
	// Ownership can only be restored when running as root (as the daemon does).
	// Chown before chmod since chown clears the setuid/setgid bits.
	if os.Geteuid() == 0 {
		if err := os.Lchown(target, header.Uid, header.Gid); err != nil {
			return err
		}
	}
	if header.Typeflag == tar.TypeSymlink {
		return nil
	}
	mode := header.FileInfo().Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
	return os.Chmod(target, mode)
}
