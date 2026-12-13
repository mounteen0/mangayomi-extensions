.PHONY: all build dev test clean deps install

PLUGIN_NAME = novel-glossary
OUTPUT_DIR  = build
OUTPUT      = $(OUTPUT_DIR)/$(PLUGIN_NAME).so

all: build

deps:
	GOTOOLCHAIN=auto go mod tidy
	GOTOOLCHAIN=auto go mod download

test:
	GOTOOLCHAIN=auto go test -race -v ./...

build:
	@mkdir -p $(OUTPUT_DIR)
	GOTOOLCHAIN=auto CGO_ENABLED=1 go build -buildmode=plugin -ldflags="-w -s" -trimpath -o $(OUTPUT) main.go
	@echo "Built Bifrost Go plugin: $(OUTPUT)"

dev:
	@mkdir -p $(OUTPUT_DIR)
	GOTOOLCHAIN=auto CGO_ENABLED=1 go build -buildmode=plugin -o $(OUTPUT) main.go
	@echo "Built Bifrost Go plugin (dev): $(OUTPUT)"

install: build
	@mkdir -p ~/.bifrost/plugins
	@cp $(OUTPUT) ~/.bifrost/plugins/$(PLUGIN_NAME).so
	@echo "Installed to ~/.bifrost/plugins/$(PLUGIN_NAME).so"

clean:
	@rm -rf $(OUTPUT_DIR)
