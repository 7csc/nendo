
DAEMON_BINARY=bin/nendo-daemon
CLI_BINARY=bin/nendo-cli

DAEMON_SRC=./cmd/nendo/daemon
CLI_SRC=./cmd/nendo/cli

PROTO_DIR=internal/api

GO_BUILD_ENV=CGO_ENABLED=1 GOOS=linux GOARCH=amd64

.PHONY: all build build-daemon build-cli proto tidy test daemon clean check-root pull run list stop rm count

all: build

build: build-daemon build-cli

build-daemon:
	@echo "Building daemon..."
	mkdir -p bin
	$(GO_BUILD_ENV) go build -o $(DAEMON_BINARY) $(DAEMON_SRC)

build-cli:
	@echo "Building cli..."
	mkdir -p bin
	$(GO_BUILD_ENV) go build -o $(CLI_BINARY) $(CLI_SRC)

proto:
	@echo "Generating protobuf code..."
	buf dep update
	buf generate --path $(PROTO_DIR)

test:
	@echo "Running tests..."
	go test ./...

tidy:
	@echo "Tidying go modules..."
	go mod tidy

daemon: build
	@echo "Starting daemon..."
	sudo ./$(DAEMON_BINARY)

clean:
	@echo "Cleaning up..."
	rm -rf bin
	sudo rm -rf /var/lib/nendo
	sudo rm -f /run/nendo.sock

check-root:
	@if [ "$$(id -u)" -ne 0 ]; then \
		echo "Error: This command must be run as root (use sudo)."; \
		exit 1; \
	fi

# 実行例: make pull image=alpine:latest
pull: build-cli
	./$(CLI_BINARY) pull $(image)

# 実行例: make run image=ubuntu:latest id=test cmd="/bin/sleep 1000"
run:
	./$(CLI_BINARY) run $(image) $(id) $(cmd)

list:
	./$(CLI_BINARY) list

stop:
	./$(CLI_BINARY) stop $(id)

# 実行例: make rm id=test
rm:
	./$(CLI_BINARY) rm $(id)

count:
	@echo "Counting lines of code..."
	cloc $(HOME)/nendo