package repository

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/7csc/nendo/internal/domain"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const metaFileName = "meta.json"

// InstanceLoader restores the runtime instance of an existing container.
type InstanceLoader interface {
	Load(id string) (domain.ContainerInstance, error)
}

// File system based container repository
type FileSystemContainerRepo struct {
	mu       sync.RWMutex
	cache    map[string]*domain.Container
	basePath string
	loader   InstanceLoader
}

// NewFileSystemContainerRepo creates a repository rooted at basePath.
// loader may be nil, in which case restored containers have no instance.
func NewFileSystemContainerRepo(basePath string, loader InstanceLoader) *FileSystemContainerRepo {
	return &FileSystemContainerRepo{
		cache:    make(map[string]*domain.Container),
		basePath: basePath,
		loader:   loader,
	}
}

func (r *FileSystemContainerRepo) Save(c *domain.Container) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := r.writeMeta(c.Meta); err != nil {
		return err
	}
	r.cache[c.Meta.ID] = c
	return nil
}

// writeMeta atomically persists meta. The caller must hold r.mu.
func (r *FileSystemContainerRepo) writeMeta(meta *domain.ContainerMetadata) error {
	dir := filepath.Join(r.basePath, meta.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}

	data, err := json.Marshal(meta)
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, metaFileName+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, metaFileName))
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

		data, err := os.ReadFile(filepath.Join(r.basePath, id, metaFileName))
		if err != nil {
			continue
		}
		var meta domain.ContainerMetadata
		if err := json.Unmarshal(data, &meta); err != nil {
			slog.Warn("Ignoring container with broken metadata", "id", id, "error", err)
			continue
		}

		c := &domain.Container{Meta: &meta}
		if r.loader != nil {
			instance, err := r.loader.Load(id)
			if err != nil {
				slog.Warn("Container found in meta but failed to load state", "id", id, "error", err)
				meta.Status = domain.StatusStopped
			} else {
				// Only assign on success so that Instance stays a true nil interface.
				c.Instance = instance
			}
		}

		r.cache[id] = c
		result = append(result, c)
	}
	return result, nil
}

func (r *FileSystemContainerRepo) List() []*domain.Container {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]*domain.Container, 0, len(r.cache))
	for _, c := range r.cache {
		meta := *c.Meta
		result = append(result, &domain.Container{Meta: &meta, Instance: c.Instance})
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Meta.CreatedAt.Before(result[j].Meta.CreatedAt)
	})
	return result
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
	if err := os.RemoveAll(filepath.Join(r.basePath, id)); err != nil {
		return err
	}
	delete(r.cache, id)
	return nil
}

func (r *FileSystemContainerRepo) UpdateStatus(id, s string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	c, ok := r.cache[id]
	if !ok {
		return status.Errorf(codes.NotFound, "container %s not found", id)
	}
	// Replace rather than mutate the metadata so that readers holding the
	// previous pointer never observe a partial update.
	meta := *c.Meta
	meta.Status = s
	meta.UpdatedAt = time.Now()
	if err := r.writeMeta(&meta); err != nil {
		return err
	}
	c.Meta = &meta
	return nil
}
