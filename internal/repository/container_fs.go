//go:build linux

package repository

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/7csc/nendo/internal/domain"
	"github.com/opencontainers/runc/libcontainer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// File system based container repository
type FileSystemContainerRepo struct {
	mu       sync.RWMutex
	cache    map[string]*domain.Container
	basePath string
}

func NewFileSystemContainerRepo(basePath string) *FileSystemContainerRepo {
	return &FileSystemContainerRepo{
		cache:    make(map[string]*domain.Container),
		basePath: basePath,
	}
}

func (r *FileSystemContainerRepo) Save(c *domain.Container) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	dir := filepath.Join(r.basePath, c.Meta.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}

	file, err := os.Create(filepath.Join(dir, "meta.json"))
	if err != nil {
		return err
	}
	defer file.Close()

	if err := json.NewEncoder(file).Encode(c.Meta); err != nil {
		return err
	}

	r.cache[c.Meta.ID] = c
	return nil
}

func (r *FileSystemContainerRepo) LoadAll() ([]*domain.Container, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	entries, err := os.ReadDir(r.basePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var result []*domain.Container
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()

		metaPath := filepath.Join(r.basePath, id, "meta.json")
		file, err := os.Open(metaPath)
		if err != nil {
			continue
		}

		var meta domain.ContainerMetadata
		if err := json.NewDecoder(file).Decode(&meta); err != nil {
			file.Close()
			continue
		}
		file.Close()

		instance, err := libcontainer.Load(r.basePath, id)
		if err != nil {
			slog.Warn("Container found in meta but failed to load state", "id", id, "error", err)
			meta.Status = "stopped"
		}

		c := &domain.Container{
			Meta:     &meta,
			Instance: instance,
		}
		r.cache[id] = c
		result = append(result, c)
	}
	return result, nil
}

func (r *FileSystemContainerRepo) Find(id string) (*domain.Container, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if c, ok := r.cache[id]; ok {
		return c, nil
	}
	return nil, status.Errorf(codes.NotFound, "container %s not found", id)
}

func (r *FileSystemContainerRepo) Delete(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.cache[id]; !ok {
		return status.Errorf(codes.NotFound, "container %s not found", id)
	}
	os.RemoveAll(filepath.Join(r.basePath, id))
	delete(r.cache, id)
	return nil
}

func (r *FileSystemContainerRepo) UpdateStatus(id, s string) error {
	c, err := r.Find(id)
	if err != nil {
		return err
	}
	c.Meta.Status = s
	return r.Save(c)
}
