package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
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

var RootCmd = &cobra.Command{
	Use:   "nendo",
	Short: "CLI for nendo runtime",
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		var err error
		// ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		// defer cancel()

		conn, err := grpc.NewClient("unix://"+sockAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			return fmt.Errorf("connection failed: %v\n(Is the daemon running?)", err)
		}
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

	RootCmd.AddCommand(pullCmd)
	RootCmd.AddCommand(runCmd)
	RootCmd.AddCommand(stopCmd)
	RootCmd.AddCommand(rmCmd)
	RootCmd.AddCommand(listCmd)
	RootCmd.AddCommand(execCmd)
}

var pullCmd = &cobra.Command{
	Use:   "pull [image]",
	Short: "Pull on image from a registry",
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
					bar.Set64(resp.Current)
				} else {
					bar.Set64(resp.Current)
				}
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

		fmt.Printf("Running container %s (%s)...\n", id, image)

		stream, err := client.RunContainer(context.Background(), &api.RunContainerRequest{
			ImageName:   image,
			ContainerId: id,
			Command:     command,
		})
		if err != nil {
			return fmt.Errorf("failed to start container: %w", err)
		}

		for {
			resp, err := stream.Recv()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("failed to receive response: %w", err)
			}
			if resp.Output != "" {
				fmt.Println(resp.Output)
			}
		}
		fmt.Println("\nContainer finished")
		return nil
	},
}

var stopCmd = &cobra.Command{
	Use:   "stop [id]",
	Short: "Stop a running contaiener",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id := args[0]
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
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
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)

		resp, err := client.ListContainers(ctx, &api.ListContainersRequest{})
		if err != nil {
			return err
		}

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

			createdAt, _ := time.Parse(time.RFC3339, c.CreatedAt)
			relative_time := humanize.Time(createdAt)
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", c.Id, c.Image, statusStr, relative_time)
		}

		w.Flush()
		return nil
	},
}

var execCmd = &cobra.Command{
	Use:   "exec [id] [command...]",
	Short: "Execute a command in a running container",
	Args:  cobra.MinimumNArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		id := args[0]
		command := args[1:]

		if term.IsTerminal(int(os.Stdin.Fd())) {
			oldState, err := term.MakeRaw(int(os.Stdin.Fd()))
			if err != nil {
				return fmt.Errorf("failed to set raw mode: %w", err)
			}
			defer term.Restore(int(os.Stdin.Fd()), oldState)
		}

		stream, err := client.ExecContainer(context.Background())
		if err != nil {
			return fmt.Errorf("failed to start exec stream: %w", err)
		}

		err = stream.Send(&api.ExecRequest{
			Data: &api.ExecRequest_Start{
				Start: &api.ExecStart{
					ContainerId: id,
					Command:     command,
					Tty:         true,
				},
			},
		})
		if err != nil {
			return fmt.Errorf("failed to send init config: %w", err)
		}

		go func() {
			buf := make([]byte, 1024)
			for {
				n, err := os.Stdin.Read(buf)
				if err != nil {
					if err == io.EOF {
						stream.CloseSend()
						return
					}
					return
				}
				if n > 0 {
					err = stream.Send(&api.ExecRequest{
						Data: &api.ExecRequest_Stdin{
							Stdin: buf[:n],
						},
					})
					if err != nil {
						return
					}
				}
			}
		}()

		for {
			resp, err := stream.Recv()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("exec stream error: %w", err)
			}
			if len(resp.Stdout) > 0 {
				fmt.Print(string(resp.Stdout))
			}
			if len(resp.Stderr) > 0 {
				os.Stderr.Write(resp.Stderr)
			}
		}
		return nil
	},
}
