# Nendo

Nendo is an experimental container runtime implemented in Go.
It utilizes `libcontainer` (the core library of runc), which complies with OCI (Open Container Initiative) standards, allowing for the creation, execution, and management of containers on Linux.

Designed primarily for educational purposes and to understand the inner workings of container runtimes, it adopts a gRPC-based client-server architecture, simulating a configuration closer to real-world operations.

## Features

- **Client-Server Architecture**: A daemon process runs in the background, operated via a CLI tool through gRPC.
- **Image Management**: Supports pulling container images from remote registries like Docker Hub.
- **Basic Container Operations**: Supports creating (Run), listing (List), stopping (Stop), and removing (Remove) containers.
- **Simple Implementation**: Focuses on core container runtime functionalities by stripping away complex features.

## Requirements

- **OS**: Linux (Environments where cgroups v2, namespaces, etc., are available)
- **Go**: 1.25 or higher
- **Privileges**: Root privileges (`sudo`) are required (for manipulating namespaces and file systems).

## Installation

Clone the source code and build the binaries.

### 1. Clone the repository

```bash
git clone https://github.com/7csc/nendo.git
cd nendo
```

### 2. Build

Use the `make` command to build both the daemon (`nendo-daemon`) and the CLI (`nendo-cli`).

```bash
# Tidy dependencies
go mod tidy

# Build binaries
make build
```

Upon successful build, binaries will be generated in the `bin/` directory.

- `bin/nendo-daemon`: Server (Daemon) process
- `bin/nendo-cli`: Client CLI tool

## Usage

To perform operations, first start the daemon, then send commands via the CLI from another terminal.
All operations require `sudo` (root privileges).

### Step 1: Start the Daemon

Start the daemon to listen for requests.
Logs will be output to stdout.

```bash
sudo ./bin/nendo-daemon
# Or: make daemon
```

### Step 2: Client Operations

Open another terminal and use the CLI tool to perform operations.

#### Pull an Image

Fetch an image from Docker Hub.

```bash
# syntax: sudo ./bin/nendo-cli pull <image_name>
sudo ./bin/nendo-cli pull ubuntu:latest
sudo ./bin/nendo-cli pull alpine:latest
```

#### Run a Container

Start a container using a specified image.
`<id>` must be an arbitrary unique string.

```bash
# syntax: sudo ./bin/nendo-cli run [-d] <image_name> <id> <command...>

# Example: Run a command and stream its output until it exits
sudo ./bin/nendo-cli run alpine my-alpine sh -c 'echo hello'

# Example: Run sleep command in an ubuntu container in the background
sudo ./bin/nendo-cli run -d ubuntu:latest my-ubuntu sleep 1000
```

Without `-d`, the CLI streams the container's output until it exits. Interrupting the CLI (e.g. with Ctrl-C) detaches from the container without stopping it.
Short image names are normalized, so `alpine`, `alpine:latest` and `docker.io/library/alpine:latest` refer to the same image.

> **Note**: The current implementation does not support interactive mode for `run` (equivalent to `-it`). Use `exec` to interact with a running container.

#### Execute a Command in a Running Container

```bash
# syntax: sudo ./bin/nendo-cli exec <id> <command...>

# Start an interactive shell
sudo ./bin/nendo-cli exec my-ubuntu bash

# Pipe data in and out
echo hello | sudo ./bin/nendo-cli exec my-ubuntu cat
```

A pseudo terminal is allocated when both stdin and stdout are terminals, and its size follows the local terminal.
The exit code of the command is returned as the exit code of the CLI.

#### List Containers

Display a list of currently created containers.

```bash
sudo ./bin/nendo-cli list
```

Example Output:
```text
ID              IMAGE           STATUS     CREATED
my-ubuntu       ubuntu:latest   running    2 minutes ago
```

#### Check Logs

Show the output of a container. Use `-f` to keep following the output until the container stops.

```bash
sudo ./bin/nendo-cli logs my-ubuntu
sudo ./bin/nendo-cli logs -f my-ubuntu
```

The output is also recorded in `/var/lib/nendo/containers/<id>/container.log`.

#### Stop a Container

Stop a running container. It is sent `SIGTERM`, and `SIGKILL` if it has not exited after 10 seconds.

```bash
sudo ./bin/nendo-cli stop my-ubuntu
```

#### Remove a Container

Remove a stopped container.

```bash
sudo ./bin/nendo-cli rm my-ubuntu
```

## License

[MIT License](LICENSE)