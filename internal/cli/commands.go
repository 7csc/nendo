package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"text/tabwriter"

	"github.com/7csc/nendo/internal/api"
	"github.com/dustin/go-humanize"
	"github.com/fatih/color"
	"github.com/schollz/progressbar/v3"
	"github.com/spf13/cobra"
	"golang.org/x/term"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const defaultSockAddr = "/run/nendo.sock"

var (
	sockAddr string
	conn     *grpc.ClientConn
	client   api.ContainerServiceClient
)

// ExitCodeError reports that the CLI should exit with Code without printing
// anything, e.g. to propagate the exit code of an exec'd process.
type ExitCodeError struct {
	Code int
}

func (e *ExitCodeError) Error() string {
	return fmt.Sprintf("exit status %d", e.Code)
}

var RootCmd = &cobra.Command{
	Use:   "nendo",
	Short: "CLI for nendo runtime",
	// main prints errors itself.
	SilenceErrors: true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		// Arguments are valid at this point, so later errors are not usage errors.
		cmd.SilenceUsage = true

		c, err := grpc.NewClient("unix://"+sockAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			return fmt.Errorf("connection failed: %v\n(Is the daemon running?)", err)
		}
		conn = c
		client = api.NewContainerServiceClient(conn)
		return nil
	},

	PersistentPostRun: func(cmd *cobra.Command, args []string) {
		if conn != nil {
			conn.Close()
		}
	},
}

func init() {
	RootCmd.PersistentFlags().StringVar(&sockAddr, "sock", defaultSockAddr, "Path to the daemon socket")

	// Flags after the first argument belong to the container command
	// (e.g. `nendo exec id ls -la`), not to nendo.
	runCmd.Flags().SetInterspersed(false)
	execCmd.Flags().SetInterspersed(false)

	runCmd.Flags().BoolVarP(&runDetach, "detach", "d", false, "Run the container in the background and print its ID")
	logsCmd.Flags().BoolVarP(&logsFollow, "follow", "f", false, "Follow log output until the container stops")

	RootCmd.AddCommand(pullCmd)
	RootCmd.AddCommand(runCmd)
	RootCmd.AddCommand(stopCmd)
	RootCmd.AddCommand(rmCmd)
	RootCmd.AddCommand(listCmd)
	RootCmd.AddCommand(execCmd)
	RootCmd.AddCommand(logsCmd)
}

var pullCmd = &cobra.Command{
	Use:   "pull [image]",
	Short: "Pull an image from a registry",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		image := args[0]
		fmt.Printf("Pulling %s...\n", image)

		// Set a timeout considering the possibility that image pulling may take time.
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
		defer cancel()

		stream, err := client.PullImage(ctx, &api.PullImageRequest{ImageName: image})
		if err != nil {
			return err
		}

		var bar *progressbar.ProgressBar

		for {
			resp, err := stream.Recv()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("pull error: %w", err)
			}

			if resp.Total > 0 {
				if bar == nil {
					bar = progressbar.DefaultBytes(
						resp.Total,
						"downloading",
					)
				} else if resp.Total != int64(bar.GetMax64()) {
					bar.ChangeMax64(resp.Total)
				}
				bar.Set64(resp.Current)
			}
		}

		if bar != nil {
			bar.Finish()
			fmt.Println()
		}
		fmt.Println("Image pulled successfully")
		return nil
	},
}

var runDetach bool

var runCmd = &cobra.Command{
	Use:   "run [image] [id] [command...]",
	Short: "Run a command in a new container",
	Args:  cobra.MinimumNArgs(3),
	RunE: func(cmd *cobra.Command, args []string) error {
		image := args[0]
		id := args[1]
		var command []string
		if len(args) == 3 && strings.Contains(args[2], " ") {
			command = strings.Fields(args[2])
		} else {
			command = args[2:]
		}

		// Cancelling the stream detaches from the container without stopping it.
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		stream, err := client.RunContainer(ctx, &api.RunContainerRequest{
			ImageName:   image,
			ContainerId: id,
			Command:     command,
		})
		if err != nil {
			return fmt.Errorf("failed to start container: %w", err)
		}

		// The first message confirms that the container has started.
		if _, err := stream.Recv(); err != nil {
			return fmt.Errorf("failed to start container: %w", err)
		}
		if runDetach {
			fmt.Println(id)
			return nil
		}

		for {
			resp, err := stream.Recv()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("failed to receive response: %w", err)
			}
			os.Stdout.Write(resp.Output)
		}
		return nil
	},
}

var stopCmd = &cobra.Command{
	Use:   "stop [id]",
	Short: "Stop a running container",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id := args[0]
		// Leave room for the daemon's grace period before it resorts to SIGKILL.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		_, err := client.StopContainer(ctx, &api.StopContainerRequest{ContainerId: id})
		if err != nil {
			return err
		}
		fmt.Printf("Container %s stopped\n", id)
		return nil
	},
}

var rmCmd = &cobra.Command{
	Use:   "rm [id]",
	Short: "Remove a stopped container",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id := args[0]
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		_, err := client.RemoveContainer(ctx, &api.RemoveContainerRequest{ContainerId: id})
		if err != nil {
			return err
		}
		fmt.Printf("Container %s removed\n", id)
		return nil
	},
}

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "List all containers",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		resp, err := client.ListContainers(ctx, &api.ListContainersRequest{})
		if err != nil {
			return err
		}

		w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
		fmt.Fprintln(w, "ID\tIMAGE\tSTATUS\tCREATED")

		green := color.New(color.FgGreen).SprintFunc()
		red := color.New(color.FgRed).SprintFunc()
		yellow := color.New(color.FgYellow).SprintFunc()

		for _, c := range resp.Containers {
			var statusStr string
			switch c.Status {
			case "running":
				statusStr = green(c.Status)
			case "stopped":
				statusStr = red(c.Status)
			default:
				statusStr = yellow(c.Status)
			}

			created := c.CreatedAt
			if createdAt, err := time.Parse(time.RFC3339, c.CreatedAt); err == nil {
				created = humanize.Time(createdAt)
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", c.Id, c.Image, statusStr, created)
		}

		return w.Flush()
	},
}

var execCmd = &cobra.Command{
	Use:   "exec [id] [command...]",
	Short: "Execute a command in a running container",
	Args:  cobra.MinimumNArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		id := args[0]
		command := args[1:]

		stdinFd := int(os.Stdin.Fd())
		stdoutFd := int(os.Stdout.Fd())
		// Only allocate a TTY when attached to a terminal, so that piping
		// data in and out (e.g. `echo hi | nendo exec id cat`) works.
		tty := term.IsTerminal(stdinFd) && term.IsTerminal(stdoutFd)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		stream, err := client.ExecContainer(ctx)
		if err != nil {
			return fmt.Errorf("failed to start exec stream: %w", err)
		}

		// Send and CloseSend must not be called concurrently.
		var sendMu sync.Mutex
		send := func(req *api.ExecRequest) error {
			sendMu.Lock()
			defer sendMu.Unlock()
			return stream.Send(req)
		}

		start := &api.ExecStart{
			ContainerId: id,
			Command:     command,
			Tty:         tty,
		}
		if tty {
			start.Size = terminalSize(stdoutFd)
		}
		if err := send(&api.ExecRequest{Data: &api.ExecRequest_Start{Start: start}}); err != nil {
			return fmt.Errorf("failed to send init config: %w", err)
		}

		if tty {
			oldState, err := term.MakeRaw(stdinFd)
			if err != nil {
				return fmt.Errorf("failed to set raw mode: %w", err)
			}
			defer term.Restore(stdinFd, oldState)

			stopResize := watchResize(stdoutFd, func(size *api.TerminalSize) {
				_ = send(&api.ExecRequest{Data: &api.ExecRequest_Resize{Resize: size}})
			})
			defer stopResize()
		}

		go func() {
			buf := make([]byte, 32*1024)
			for {
				n, err := os.Stdin.Read(buf)
				if n > 0 {
					if sendErr := send(&api.ExecRequest{Data: &api.ExecRequest_Stdin{Stdin: buf[:n]}}); sendErr != nil {
						return
					}
				}
				if err != nil {
					sendMu.Lock()
					stream.CloseSend()
					sendMu.Unlock()
					return
				}
			}
		}()

		exitCode := 0
		for {
			resp, err := stream.Recv()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("exec stream error: %w", err)
			}
			if len(resp.Stdout) > 0 {
				os.Stdout.Write(resp.Stdout)
			}
			if len(resp.Stderr) > 0 {
				os.Stderr.Write(resp.Stderr)
			}
			if resp.ExitCode != nil {
				exitCode = int(resp.GetExitCode())
			}
		}
		if exitCode != 0 {
			return &ExitCodeError{Code: exitCode}
		}
		return nil
	},
}

// terminalSize returns the size of the terminal fd, or nil if unknown.
func terminalSize(fd int) *api.TerminalSize {
	width, height, err := term.GetSize(fd)
	if err != nil {
		return nil
	}
	return &api.TerminalSize{Rows: uint32(height), Cols: uint32(width)}
}

var logsFollow bool

var logsCmd = &cobra.Command{
	Use:   "logs [id]",
	Short: "Show the output of a container",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		stream, err := client.ContainerLogs(context.Background(), &api.ContainerLogsRequest{
			ContainerId: args[0],
			Follow:      logsFollow,
		})
		if err != nil {
			return err
		}

		for {
			resp, err := stream.Recv()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return fmt.Errorf("failed to receive logs: %w", err)
			}
			os.Stdout.Write(resp.Data)
		}
	},
}
