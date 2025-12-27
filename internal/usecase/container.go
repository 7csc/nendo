//go:build linux

package usecase

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/7csc/nendo/internal/domain"
	"github.com/creack/pty"
	_ "github.com/opencontainers/cgroups/devices"
	"github.com/opencontainers/runc/libcontainer"
	"github.com/opencontainers/runc/libcontainer/configs"
	"github.com/opencontainers/runc/libcontainer/devices"
)

type ContainerUsecase struct {
	cRepo domain.ContainerRepository
	iRepo domain.ImageRepository

	factory  ContainerFactory
	stateDir string
}

func NewContainerUsecase(cRepo domain.ContainerRepository, iRepo domain.ImageRepository, factory ContainerFactory, stateDir string) (*ContainerUsecase, error) {
	uc := &ContainerUsecase{
		cRepo:    cRepo,
		iRepo:    iRepo,
		factory:  factory,
		stateDir: stateDir,
	}

	if _, err := uc.cRepo.LoadAll(); err != nil {
		slog.Warn("Failed to restore containers", "error", err)
	}
	return uc, nil
}

func (u *ContainerUsecase) PullImage(ctx context.Context, name string, onProgress func(int64, int64)) error {
	return u.iRepo.Pull(name, onProgress)
}

func (u *ContainerUsecase) RunContainer(ctx context.Context, id, imageName string, command []string, outputWriter io.Writer) error {
	if _, err := u.cRepo.Find(id); err == nil {
		return fmt.Errorf("container %s already exists", id)
	}

	rootfs, err := u.iRepo.GetRootfsPath(imageName)
	if err != nil {
		return fmt.Errorf("image not found: %v", err)
	}

	config := generateConfig(id, rootfs)

	container, err := u.factory.Create(id, config)
	if err != nil {
		return fmt.Errorf("failed to create container: %v", err)
	}

	logFile, err := os.Create(filepath.Join(u.stateDir, id, "container.log"))
	if err != nil {
		container.Destroy()
		return err
	}

	multiWriter := io.MultiWriter(logFile, outputWriter)

	process := &libcontainer.Process{
		Args:   command,
		Env:    []string{"PATH=/bin:/usr/bin:/sbin:/usr/sbin", "TERM=xterm"},
		UID:    0,
		GID:    0,
		Stdout: multiWriter,
		Stderr: multiWriter,
		Init:   true,
	}

	if err := container.Run(process); err != nil {
		container.Destroy()
		logFile.Close()
		return fmt.Errorf("failed to run container: %v", err)
	}

	meta := &domain.ContainerMetadata{
		ID:        id,
		Image:     imageName,
		Command:   fmt.Sprintf("%v", command),
		CreatedAt: time.Now(),
		Status:    "running",
	}
	if err := u.cRepo.Save(&domain.Container{Meta: meta, Instance: container}); err != nil {
		return err
	}

	go func() {
		defer logFile.Close()

		if w, ok := outputWriter.(io.Closer); ok {
			defer w.Close()
		}

		process.Wait()
		slog.Info("Container exited", "id", id)
		u.cRepo.UpdateStatus(id, "exited")
	}()

	return nil
}

func (u *ContainerUsecase) StopContainer(ctx context.Context, id string) error {
	c, err := u.cRepo.Find(id)
	if err != nil {
		return err
	}
	if c.Instance == nil {
		return fmt.Errorf("container instance not loaded")
	}
	if err := c.Instance.Signal(syscall.SIGTERM); err != nil {
		return err
	}

	select {
	case <-time.After(1 * time.Second):
		s, err := c.Instance.Status()
		if err == nil && s == libcontainer.Running {
			c.Instance.Signal(syscall.SIGKILL)
		}
	case <-ctx.Done():
		return ctx.Err()
	}

	u.cRepo.UpdateStatus(id, "stopped")
	return nil
}

func (u *ContainerUsecase) RemoveContainer(ctx context.Context, id string) error {
	c, err := u.cRepo.Find(id)
	if err != nil {
		return err
	}
	if c.Instance != nil {
		status, err := c.Instance.Status()
		if err == nil && status == libcontainer.Running {
			return fmt.Errorf("cannot remove running container")
		}
		c.Instance.Destroy()
	}
	return u.cRepo.Delete(id)
}

func (u *ContainerUsecase) ListContainers(ctx context.Context) []*domain.ContainerMetadata {
	containers, _ := u.cRepo.LoadAll()
	var metas []*domain.ContainerMetadata
	for _, c := range containers {
		if c.Instance != nil {
			s, err := c.Instance.Status()
			if err == nil {
				c.Meta.Status = s.String()
			}
		}
		metas = append(metas, c.Meta)
	}
	return metas
}

func (u *ContainerUsecase) ExecContainer(ctx context.Context, id string, command []string, stdin io.Reader, stdout, stderr io.Writer) error {
	container, err := u.factory.Load(id)
	if err != nil {
		return fmt.Errorf("failed to load container %s: %v", id, err)
	}

	status, err := container.Status()
	if err != nil || status != libcontainer.Running {
		return fmt.Errorf("container %s is not running", id)
	}

	ptmx, pts, err := pty.Open()
	if err != nil {
		return fmt.Errorf("failed to open pty: %v", err)
	}

	defer func() {
		_ = ptmx.Close()
		_ = pts.Close()
	}()

	process := &libcontainer.Process{
		Args: command,
		Env: []string{
			"PATH=/bin:/usr/bin:/sbin:/usr/sbin",
			"TERM=xterm-256color",
			"HOME=/root",
			"USER=root",
			fmt.Sprintf("HOSTNAME=%s", id),
		},
		UID:    0,
		GID:    0,
		Cwd:    "/",
		Stdin:  pts,
		Stdout: pts,
		Stderr: pts,

		ConsoleWidth:  80,
		ConsoleHeight: 24,
	}

	// Run process in the container
	// container.Run() execute a process on an existing container.
	if err := container.Run(process); err != nil {
		return fmt.Errorf("failed to start exec process: %v", err)
	}

	errCh := make(chan error, 2)

	go func() {
		_, err := io.Copy(ptmx, stdin)
		errCh <- err
	}()

	go func() {
		_, err := io.Copy(stdout, ptmx)
		errCh <- err
	}()

	go func() {
		_, err := io.Copy(stderr, ptmx)
		errCh <- err
	}()
	// Wait for the process to complete(remain until it exits)
	_, err = process.Wait()
	if err != nil {
		return fmt.Errorf("exec process failed: %v", err)
	}

	return nil
}

// ToDo: Fix deprecated usage of library
func generateConfig(id, rootfs string) *configs.Config {
	defaultMountFlags := syscall.MS_NOEXEC | syscall.MS_NOSUID

	allowedDevices := []*devices.Rule{
		{
			Type:        'a',
			Major:       -1,
			Minor:       -1,
			Permissions: "rwm",
			Allow:       true,
		},
	}

	devices := []*devices.Device{
		{
			Rule: devices.Rule{
				Type:        devices.CharDevice,
				Major:       1,
				Minor:       3,
				Permissions: "rwm",
				Allow:       true,
			},
			Path:     "/dev/null",
			FileMode: 0666,
			Uid:      0,
			Gid:      0,
		},
		{
			Rule: devices.Rule{
				Type:        devices.CharDevice,
				Major:       1,
				Minor:       5,
				Permissions: "rwm",
				Allow:       true,
			},
			Path:     "/dev/zero",
			FileMode: 0666,
			Uid:      0,
			Gid:      0,
		},
		{
			Rule: devices.Rule{
				Type:        devices.CharDevice,
				Major:       1,
				Minor:       7,
				Permissions: "rwm",
				Allow:       true,
			},
			Path:     "/dev/full",
			FileMode: 0666,
			Uid:      0,
			Gid:      0,
		},
		{
			Rule: devices.Rule{
				Type:        devices.CharDevice,
				Major:       5,
				Minor:       0,
				Permissions: "rwm",
				Allow:       true,
			},
			Path:     "/dev/tty",
			FileMode: 0666,
			Uid:      0,
			Gid:      0,
		},
		{
			Rule: devices.Rule{
				Type:        devices.CharDevice,
				Major:       1,
				Minor:       8,
				Permissions: "rwm",
				Allow:       true,
			},
			Path:     "/dev/random",
			FileMode: 0666,
			Uid:      0,
			Gid:      0,
		},
		{
			Rule: devices.Rule{
				Type:        devices.CharDevice,
				Major:       1,
				Minor:       9,
				Permissions: "rwm",
				Allow:       true,
			},
			Path:     "/dev/urandom",
			FileMode: 0666,
			Uid:      0,
			Gid:      0,
		},
	}

	return &configs.Config{
		Rootfs: rootfs,
		Capabilities: &configs.Capabilities{
			Bounding: []string{"CAP_CHOWN", "CAP_DAC_OVERRIDE", "CAP_FOWNER", "CAP_MKNOD", "CAP_NET_RAW", "CAP_SETGID", "CAP_SETUID", "CAP_SETFCAP", "CAP_SETPCAP", "CAP_NET_BIND_SERVICE", "CAP_SYS_CHROOT", "CAP_KILL", "CAP_AUDIT_WRITE"},
		},
		Namespaces: configs.Namespaces([]configs.Namespace{
			{Type: configs.NEWNS},
			{Type: configs.NEWPID},
			{Type: configs.NEWIPC},
			{Type: configs.NEWUTS},
			// {Type: configs.NEWNET},
			// {Type: configs.NEWCGROUP},
		}),
		Cgroups: &configs.Cgroup{
			Name:   id,
			Parent: "system",
			Resources: &configs.Resources{
				Memory:  512 * 1024 * 1024,
				Devices: allowedDevices,
			},
		},
		Mounts: []*configs.Mount{
			{Source: "proc", Destination: "/proc", Device: "proc", Flags: defaultMountFlags},
			{Source: "sysfs", Destination: "/sys", Device: "sysfs", Flags: defaultMountFlags},
			{Source: "tmpfs", Destination: "/dev", Device: "tmpfs", Flags: defaultMountFlags},
		},
		Devices:  devices,
		Hostname: id,
	}
}
