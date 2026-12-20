# One entry point for the three moving parts. Everything runs from the repo
# root of the project checkout; the daemon expects reel-inbox/ as its cwd.
SHELL := /bin/bash
ROOT := $(dir $(abspath $(lastword $(MAKEFILE_LIST))))
GO := $(HOME)/.local/go-sdk/bin/go
export PATH := $(HOME)/.local/go-sdk/bin:$(HOME)/.local/bin:$(PATH)

.PHONY: all setup go-deps build run-daemon test-mcp check

all: build

# Toolchains + language deps. No sudo: Go comes from go.dev into ~/.local/go-sdk.
setup:
	$(GO) mod download
	@if command -v uv >/dev/null; then \
		uv venv $(ROOT)worker/.venv && \
		uv pip install --python $(ROOT)worker/.venv/bin/python -r $(ROOT)worker/requirements.txt; \
	else \
		python3 -m venv $(ROOT)worker/.venv && \
		$(ROOT)worker/.venv/bin/pip install -r $(ROOT)worker/requirements.txt; \
	fi
	cd $(ROOT)mcp-server && npm install && npm run build

# Compile every component with zero errors.
check:
	cd $(ROOT) && $(GO) build ./...
	python3 -m py_compile $(ROOT)worker/extract.py
	cd $(ROOT)mcp-server && npx tsc --noEmit

build:
	cd $(ROOT) && $(GO) build -o bin/reel-daemon ./cmd/daemon
	cd $(ROOT)mcp-server && npm run build

# Start the Telegram poller with the local secrets file.
run-daemon: build
	cd $(ROOT) && set -a && . ./.env && set +a && ./bin/reel-daemon

# Insert a mock row and exercise the MCP server over stdio.
test-mcp:
	cd $(ROOT)mcp-server && npm test