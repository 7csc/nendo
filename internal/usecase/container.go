//go:build linux

package usecase

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/7csc/nendo/internal/domain"
	"github.com/creack/pty"
	_ "github.com/opencontainers/cgroups/devices"
	"github.com/opencontainers/runc/libcontainer"
)

const (
	logFileName = "container.log"

	// defaultStopTimeout is how long StopContainer waits after SIGTERM before sending SIGKILL.
	defaultStopTimeout = 10 * time.Second
	// killTimeout is how long StopContainer waits for the container to die after SIGKILL.
	killTimeout = 5 * time.Second

	statusPollInterval = 100 * time.Millisecond
	logPollInterval    = 200 * time.Millisecond

	defaultPath = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
)

type ContainerUsecase struct {
	cRepo domain.ContainerRepository
	iRepo domain.ImageRepository

	factory     ContainerFactory
	stateDir    string
	stopTimeout time.Duration
}

func NewContainerUsecase(cRepo domain.ContainerRepository, iRepo domain.ImageRepository, factory ContainerFactory, stateDir string) (*ContainerUsecase, error) {
	uc := &ContainerUsecase{
		cRepo:       cRepo,
		iRepo:       iRepo,
		factory:     factory,
		stateDir:    stateDir,
		stopTimeout: defaultStopTimeout,
	}

	if _, err := uc.cRepo.LoadAll(); err != nil {
		slog.Warn("Failed to restore containers", "error", err)
	}
	return uc, nil
}

func (u *ContainerUsecase) logPath(id string) string {
	return filepath.Join(u.stateDir, id, logFileName)
}

func (u *ContainerUsecase) PullImage(ctx context.Context, name string, onProgress func(int64, int64)) error {
	return u.iRepo.Pull(name, onProgress)
}

func (u *ContainerUsecase) RunContainer(ctx context.Context, id, imageName string, command []string, outputWriter io.Writer) error {
	if len(command) == 0 {
		return errors.New("command must not be empty")
	}
	if _, err := u.cRepo.Find(id); err == nil {
		return fmt.Errorf("container %s already exists", id)
	}

	rootfs, err := u.iRepo.GetRootfsPath(imageName)
	if err != nil {
		return fmt.Errorf("image not found: %v", err)
	}

	container, err := u.factory.Create(id, generateConfig(id, rootfs))
	if err != nil {
		return fmt.Errorf("failed to create container: %v", err)
	}

	logFile, err := os.Create(u.logPath(id))
	if err != nil {
		container.Destroy()
		return err
	}

	// The client may disconnect at any time. It must never be able to
	// block the container's output, which would stall the container itself.
	output := io.MultiWriter(logFile, &detachableWriter{w: outputWriter})

	process := &libcontainer.Process{
		Args:   command,
		Env:    []string{defaultPath, "TERM=xterm"},
		UID:    0,
		GID:    0,
		Stdout: output,
		Stderr: output,
		Init:   true,
	}

	if err := container.Run(process); err != nil {
		logFile.Close()
		container.Destroy()
		return fmt.Errorf("failed to run container: %v", err)
	}

	now := time.Now()
	meta := &domain.ContainerMetadata{
		ID:        id,
		Image:     imageName,
		Command:   strings.Join(command, " "),
		CreatedAt: now,
		UpdatedAt: now,
		Status:    domain.StatusRunning,
	}
	if err := u.cRepo.Save(&domain.Container{Meta: meta, Instance: container}); err != nil {
		// Without metadata the container could never be stopped or removed.
		_ = process.Signal(syscall.SIGKILL)
		_, _ = process.Wait()
		logFile.Close()
		container.Destroy()
		return fmt.Errorf("failed to save container %s: %w", id, err)
	}

	go func() {
		defer logFile.Close()

		if w, ok := outputWriter.(io.Closer); ok {
			defer w.Close()
		}

		if _, err := process.Wait(); err != nil {
			slog.Debug("Container process wait", "id", id, "error", err)
		}
		slog.Info("Container exited", "id", id)
		if err := u.cRepo.UpdateStatus(id, domain.StatusStopped); err != nil {
			slog.Debug("Failed to update container status", "id", id, "error", err)
		}
	}()

	return nil
}

func (u *ContainerUsecase) StopContainer(ctx context.Context, id string) error {
	c, err := u.cRepo.Find(id)
	if err != nil {
		return err
	}
	if c.Instance == nil || !isRunning(c.Instance) {
		return fmt.Errorf("container %s is not running", id)
	}
	if err := c.Instance.Signal(syscall.SIGTERM); err != nil {
		return err
	}

	stopped, err := waitStopped(ctx, c.Instance, u.stopTimeout)
	if err != nil {
		return err
	}
	if !stopped {
		slog.Info("Container did not stop in time, killing it", "id", id)
		if err := c.Instance.Signal(syscall.SIGKILL); err != nil && !errors.Is(err, libcontainer.ErrNotRunning) {
			return err
		}
		if stopped, err = waitStopped(ctx, c.Instance, killTimeout); err != nil {
			return err
		}
		if !stopped {
			return fmt.Errorf("container %s did not stop", id)
		}
	}

	return u.cRepo.UpdateStatus(id, domain.StatusStopped)
}

func isRunning(instance domain.ContainerInstance) bool {
	s, err := instance.Status()
	return err == nil && s == libcontainer.Running
}

// waitStopped polls until instance stops running. It reports false if the
// instance is still running once timeout has elapsed.
func waitStopped(ctx context.Context, instance domain.ContainerInstance, timeout time.Duration) (bool, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(statusPollInterval)
	defer ticker.Stop()

	for {
		if !isRunning(instance) {
			return true, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-deadline.C:
			return false, nil
		case <-ticker.C:
		}
	}
}

func (u *ContainerUsecase) RemoveContainer(ctx context.Context, id string) error {
	c, err := u.cRepo.Find(id)
	if err != nil {
		return err
	}
	if c.Instance != nil {
		if isRunning(c.Instance) {
			return fmt.Errorf("cannot remove running container %s", id)
		}
		if err := c.Instance.Destroy(); err != nil {
			return fmt.Errorf("failed to destroy container %s: %w", id, err)
		}
	}
	return u.cRepo.Delete(id)
}

func (u *ContainerUsecase) ListContainers(ctx context.Context) []*domain.ContainerMetadata {
	containers := u.cRepo.List()
	metas := make([]*domain.ContainerMetadata, 0, len(containers))
	for _, c := range containers {
		if c.Instance != nil {
			if s, err := c.Instance.Status(); err == nil {
				c.Meta.Status = s.String()
			}
		}
		metas = append(metas, c.Meta)
	}
	return metas
}

func (u *ContainerUsecase) ExecContainer(ctx context.Context, id string, opts ExecOptions) (int, error) {
	if len(opts.Command) == 0 {
		return -1, errors.New("command must not be empty")
	}

	container, err := u.factory.Load(id)
	if err != nil {
		return -1, fmt.Errorf("failed to load container %s: %v", id, err)
	}
	if !isRunning(container) {
		return -1, fmt.Errorf("container %s is not running", id)
	}

	process := &libcontainer.Process{
		Args: opts.Command,
		Env: []string{
			defaultPath,
			"HOME=/root",
			"USER=root",
			fmt.Sprintf("HOSTNAME=%s", id),
		},
		UID: 0,
		GID: 0,
		Cwd: "/",
	}

	if opts.Tty {
		process.Env = append(process.Env, "TERM=xterm-256color")
		return execWithTTY(ctx, container, process, opts)
	}
	return execWithPipes(ctx, container, process, opts)
}

func execWithPipes(ctx context.Context, container domain.ContainerInstance, process *libcontainer.Process, opts ExecOptions) (int, error) {
	// Give the process a real pipe rather than opts.Stdin itself: for a
	// non-file reader, Wait would not return until opts.Stdin hit EOF, even
	// after the process has exited.
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return -1, err
	}
	defer stdinW.Close()

	process.Stdin = stdinR
	process.Stdout = opts.Stdout
	process.Stderr = opts.Stderr

	err = container.Run(process)
	stdinR.Close()
	if err != nil {
		return -1, fmt.Errorf("failed to start exec process: %v", err)
	}

	if opts.Stdin == nil {
		stdinW.Close()
	} else {
		go func() {
			_, _ = io.Copy(stdinW, opts.Stdin)
			// Forward EOF to the process.
			stdinW.Close()
		}()
	}

	// Stdout and Stderr are fully copied by the time Wait returns.
	return waitProcess(ctx, process)
}

func execWithTTY(ctx context.Context, container domain.ContainerInstance, process *libcontainer.Process, opts ExecOptions) (int, error) {
	ptmx, pts, err := pty.Open()
	if err != nil {
		return -1, fmt.Errorf("failed to open pty: %v", err)
	}
	defer ptmx.Close()

	if opts.Size.Rows > 0 && opts.Size.Cols > 0 {
		_ = pty.Setsize(ptmx, toWinsize(opts.Size))
	}

	process.Stdin = pts
	process.Stdout = pts
	process.Stderr = pts

	// Run process in the container
	// container.Run() execute a process on an existing container.
	err = container.Run(process)
	// The process holds its own reference to the terminal now. Dropping ours
	// makes reads from ptmx fail once the process has exited, marking the
	// end of its output.
	pts.Close()
	if err != nil {
		return -1, fmt.Errorf("failed to start exec process: %v", err)
	}

	stopResize := make(chan struct{})
	defer close(stopResize)
	go func() {
		for {
			select {
			case size, ok := <-opts.Resize:
				if !ok {
					return
				}
				_ = pty.Setsize(ptmx, toWinsize(size))
			case <-stopResize:
				return
			}
		}
	}()

	if opts.Stdin != nil {
		go func() {
			_, _ = io.Copy(ptmx, opts.Stdin)
		}()
	}

	stdout := opts.Stdout
	if stdout == nil {
		stdout = io.Discard
	}
	outputDone := make(chan struct{})
	go func() {
		defer close(outputDone)
		// With a TTY, stdout and stderr are the same stream.
		_, _ = io.Copy(stdout, ptmx)
	}()

	code, err := waitProcess(ctx, process)

	// Deliver everything the process wrote before exiting.
	select {
	case <-outputDone:
	case <-ctx.Done():
	}
	return code, err
}

func toWinsize(size TerminalSize) *pty.Winsize {
	return &pty.Winsize{Rows: size.Rows, Cols: size.Cols}
}

// waitProcess waits for process to exit and returns its exit code. The
// process is killed if ctx is done first.
func waitProcess(ctx context.Context, process *libcontainer.Process) (int, error) {
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = process.Signal(syscall.SIGKILL)
		case <-done:
		}
	}()

	// A non-zero exit is reported as an error, but the state is still returned.
	state, err := process.Wait()
	if state == nil {
		return -1, fmt.Errorf("exec process failed: %v", err)
	}
	return exitCode(state), nil
}

// exitCode follows the shell convention of 128+N for a process killed by signal N.
func exitCode(state *os.ProcessState) int {
	if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return state.ExitCode()
}

func (u *ContainerUsecase) ContainerLogs(ctx context.Context, id string, follow bool, w io.Writer) error {
	c, err := u.cRepo.Find(id)
	if err != nil {
		return err
	}

	f, err := os.Open(u.logPath(id))
	if err != nil {
		return fmt.Errorf("failed to open logs of container %s: %w", id, err)
	}
	defer f.Close()

	ticker := time.NewTicker(logPollInterval)
	defer ticker.Stop()
	for {
		// Check before copying so that output written just before the
		// container stopped is still delivered.
		running := follow && c.Instance != nil && isRunning(c.Instance)
		if _, err := io.Copy(w, f); err != nil {
			return err
		}
		if !running {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// detachableWriter forwards writes to w until the first failure and silently
// discards everything afterwards, so that a vanished reader cannot block the
// writer.
type detachableWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (d *detachableWriter) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.w != nil {
		if _, err := d.w.Write(p); err != nil {
			d.w = nil
		}
	}
	return len(p), nil
}
