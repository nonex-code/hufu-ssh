BIN     := hufu-ssh
VERSION ?= 0.3.1
# A tag name is usually v0.1.0; assets and the binary use 0.1.0.
override VERSION := $(patsubst v%,%,$(VERSION))

# Target platform. CI passes GOOS/GOARCH (e.g. linux/arm64 from an x86 runner);
# locally they default to the host. They are unexported below so `go run` keeps
# using the host toolchain: a Windows runner building linux must not try to run
# a linux buildtool.
HOST_GOOS   := $(shell go env GOHOSTOS)
HOST_GOARCH := $(shell go env GOHOSTARCH)
ifeq ($(origin GOOS),command line)
TARGET_GOOS := $(GOOS)
else
TARGET_GOOS ?= $(HOST_GOOS)
endif
ifeq ($(origin GOARCH),command line)
TARGET_GOARCH := $(GOARCH)
else
TARGET_GOARCH ?= $(HOST_GOARCH)
endif
unexport GOOS GOARCH

EXE := $(if $(filter windows,$(TARGET_GOOS)),.exe,)

# Everything local goes into build/: the development binary, per-platform
# staging, fetched terminal libraries, release archives and SHA256SUMS.txt.
OUT        := build
ARCHIVE    := $(OUT)/$(BIN)-$(VERSION)-$(TARGET_GOOS)-$(TARGET_GOARCH)
BUILD_DIR  := $(OUT)/$(TARGET_GOOS)-$(TARGET_GOARCH)
STAGE_DIR  := $(OUT)/pkg/$(TARGET_GOOS)-$(TARGET_GOARCH)
NATIVE_DIR := $(OUT)/native/$(TARGET_GOOS)-$(TARGET_GOARCH)

LDFLAGS := -s -w -X github.com/nonex-code/hufu-ssh/internal/version.Value=$(VERSION)
ifeq ($(TARGET_GOOS),windows)
ARCHIVE := $(ARCHIVE).zip
else
ARCHIVE := $(ARCHIVE).tar.gz
endif

# The program is pure Go (mygo uses purego); static binaries are what the
# release archives expect. -race is not used through make.
export CGO_ENABLED := 0

.PHONY: all build build-dev wasm cli desktop run gui package dist checksums test vet fmt icon native embed clean help

all: build

# A self-contained binary in build/: the terminal library for the target is
# embedded and extracted to ~/.hufu-ssh/lib/vt/<sha256>/ on first use. This is
# the same layout as a release archive, so one file can be copied between
# machines of the same platform.
build: embed
	@go run ./scripts/buildtool mkdir $(OUT)
	go run ./scripts/buildtool build -goos $(TARGET_GOOS) -goarch $(TARGET_GOARCH) \
		-version $(VERSION) -out $(OUT)/$(BIN)$(EXE) \
		-tags hufu_ssh_embedvt $(if $(filter windows,$(TARGET_GOOS)),-windowsgui,)
	@echo "binary: $(OUT)/$(BIN)$(EXE)"

# The program in its two forms. On Windows this is the difference between the
# two PE subsystems; on every other system both write the same kind of file.
#
#   make desktop   build/hufu-ssh(.exe): GUI subsystem (double-click opens the
#                  window, no console window), self-contained. Same as `build`.
#   make cli       build/hufu-ssh-cli(.exe): console subsystem - stdout/stderr
#                  and the master passphrase prompt work in cmd / PowerShell /
#                  mintty, so the CLI, MCP and `serve` can run from a terminal.
desktop: build

cli: embed
	@go run ./scripts/buildtool mkdir $(OUT)
	go run ./scripts/buildtool build -goos $(TARGET_GOOS) -goarch $(TARGET_GOARCH) \
		-version $(VERSION) -out $(OUT)/$(BIN)-cli$(EXE) \
		-tags hufu_ssh_embedvt
	@echo "cli binary: $(OUT)/$(BIN)-cli$(EXE)"

# Fast local build for working on the UI: no embedded library, so the terminal
# downloads libghostty-vt at runtime (mygo's cache) like a development build.
build-dev:
	@go run ./scripts/buildtool mkdir $(OUT)
	go build -trimpath -ldflags "$(LDFLAGS)$(if $(filter windows,$(HOST_GOOS)), -H=windowsgui)" \
		-o $(OUT)/$(BIN)$(if $(filter windows,$(HOST_GOOS)),.exe,) .
	@echo "dev binary: $(OUT)/$(BIN)$(if $(filter windows,$(HOST_GOOS)),.exe,) (runtime terminal library)"

run: build
	@$(OUT)/$(BIN)$(EXE) $(ARGS)

gui: build

# One platform per runner. The terminal library is fetched for the target and
# embedded in every release binary, so Linux/macOS releases do not download it
# on first use either.
package: embed
	@go run ./scripts/buildtool mkdir $(BUILD_DIR)
	go run ./scripts/buildtool build -goos $(TARGET_GOOS) -goarch $(TARGET_GOARCH) \
		-version $(VERSION) -out $(BUILD_DIR)/$(BIN)$(EXE) \
		-tags hufu_ssh_embedvt $(if $(filter windows,$(TARGET_GOOS)),-windowsgui,)
	go run ./scripts/buildtool package \
		-goos $(TARGET_GOOS) -goarch $(TARGET_GOARCH) -version $(VERSION) \
		-bin $(BUILD_DIR)/$(BIN)$(EXE) -stage $(STAGE_DIR) -out $(OUT)
	@echo "archive: $(ARCHIVE)"

# Build every release archive locally: linux, macOS and Windows on amd64 and
# arm64. GitHub's release workflow uses the same list (buildtool platforms);
# this target is for maintainers who want the whole matrix on one machine.
dist:
	@set -e; for p in $(shell go run ./scripts/buildtool platforms); do \
		goos=$${p%/*}; goarch=$${p#*/}; \
		echo "== $$goos/$$goarch"; \
		$(MAKE) package VERSION=$(VERSION) GOOS=$$goos GOARCH=$$goarch; \
	done

# One SHA256SUMS.txt for all archives, used by the release job after it has
# downloaded every matrix artifact.
verify:
	@go run ./scripts/buildtool verify -dir $(OUT) -version $(VERSION)

checksums:
	@go run ./scripts/buildtool checksums -dir $(OUT)

# The browser front end: the program compiled for js/wasm with Go's own
# wasm_exec.js loader beside it, gzipped into the directory internal/webui
# embeds (45 MiB raw, 11 MiB gzipped). A build made after this one carries the
# page, so one binary answers a desktop window and a browser (see
# internal/webui). It prints both sizes: what the binary carries (gzip) and
# what a browser downloads (the same).
wasm:
	go run ./scripts/buildwasm -out internal/webui/dist -raw build/web -version $(VERSION)

# Fetch libghostty-vt for the target platform (sha256 checked). It lands in
# build/native/<goos>-<goarch>/.
native:
	go run scripts/fetchnative/main.go -goos $(TARGET_GOOS) -goarch $(TARGET_GOARCH) \
		-out $(NATIVE_DIR) -mirror "$(MYGO_MIRROR)"

# Copy the fetched library where the platform's go:embed can see it.
embed: native
	@go run ./scripts/buildtool embedvt -goos $(TARGET_GOOS) -goarch $(TARGET_GOARCH) \
		-native $(NATIVE_DIR) -out internal/vtlib

# Regenerate all platform icons from logo.svg: ico, icns, PNG and the Windows
# PE resource. The generated files are kept in the tree, so a plain build does
# not need MinGW.
icon:
	go run scripts/genicon/main.go
ifeq ($(HOST_GOOS),windows)
	windres -O coff -F pe-x86-64 -i rsrc.rc -o rsrc_windows_amd64.syso
else
	@echo "windres is needed to rebuild rsrc_windows_amd64.syso" >&2
endif

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -l -w .

clean:
	@go run ./scripts/buildtool clean

help:
	@echo "make build              self-contained binary in build/"
	@echo "make desktop            same as make build: the window (Windows: GUI subsystem)"
	@echo "make cli                console-subsystem binary for CLI/MCP/serve (stdout + passphrase prompt)"
	@echo "make wasm               browser front end (gzipped) into internal/webui/dist"
	@echo "make build-dev          fast build without the embedded terminal library"
	@echo "make run                build and run it (ARGS=...)"
	@echo "make package VERSION=x.y.z one platform's release archive in build/"
	@echo "make dist                package amd64+arm64 for linux, macOS and Windows"
	@echo "make checksums          build/SHA256SUMS.txt over every archive"
	@echo "make icon               regenerate ico/icns/png (and the Windows syso)"
	@echo "make test | vet | fmt   checks"
	@echo "make clean              remove build/"