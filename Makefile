PLUGIN_ID := qwencloud
VERSION ?= 1.0.0
GOOS := $(shell go env GOOS)
GOARCH := $(shell go env GOARCH)

ifeq ($(GOOS),darwin)
	EXT := dylib
else ifeq ($(GOOS),windows)
	EXT := dll
else
	EXT := so
endif

OUT := dist/$(PLUGIN_ID)-v$(VERSION)-$(GOOS)-$(GOARCH).$(EXT)
CPA_PLUGINS_DIR ?= $(HOME)/.cli-proxy-api/plugins
LDFLAGS := -s -w -X github.com/girayk/cpa-qwen-code/internal/cpa.Version=$(VERSION)

.PHONY: all test vet build install-local install clean

all: build

test:
	go vet ./...
	go test -v ./...

vet:
	go vet ./...

build:
	@mkdir -p dist
	CGO_ENABLED=1 go build -buildmode=c-shared -trimpath -ldflags "$(LDFLAGS)" -o $(OUT) ./cmd/qwencloud-plugin
	@rm -f dist/$(PLUGIN_ID)-v$(VERSION)-$(GOOS)-$(GOARCH).h
	@echo "Built $(OUT)"

install-local: build
	@mkdir -p "$(CPA_PLUGINS_DIR)/$(GOOS)/$(GOARCH)"
	rm -f "$(CPA_PLUGINS_DIR)/$(GOOS)/$(GOARCH)/$(PLUGIN_ID)-v"*.$(EXT)
	cp "$(OUT)" "$(CPA_PLUGINS_DIR)/$(GOOS)/$(GOARCH)/$(PLUGIN_ID)-v$(VERSION).$(EXT).tmp"
	chmod 0755 "$(CPA_PLUGINS_DIR)/$(GOOS)/$(GOARCH)/$(PLUGIN_ID)-v$(VERSION).$(EXT).tmp"
	mv "$(CPA_PLUGINS_DIR)/$(GOOS)/$(GOARCH)/$(PLUGIN_ID)-v$(VERSION).$(EXT).tmp" "$(CPA_PLUGINS_DIR)/$(GOOS)/$(GOARCH)/$(PLUGIN_ID)-v$(VERSION).$(EXT)"
	@echo "Installed to $(CPA_PLUGINS_DIR)/$(GOOS)/$(GOARCH)/$(PLUGIN_ID)-v$(VERSION).$(EXT)"

install: install-local

clean:
	rm -rf bin dist *.dylib *.so *.dll *.h
