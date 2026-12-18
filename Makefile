BIN := bin/wa-readonly-mcp

.PHONY: build check test smoke replay spike docker css

build:
	go build -o $(BIN) ./cmd/wa-readonly-mcp

# Everything CI runs, except smoke.
check:
	gofmt -l . | (! grep .) || (echo "gofmt needed"; exit 1)
	go vet ./...
	./scripts/check-readonly.sh
	go test ./...

test:
	go test ./...

# End-to-end on synthetic fixtures: one call per MCP tool, plus the ping (from wave 2).
smoke: build
	./scripts/smoke.sh

# Run the server on synthetic fixtures (no WhatsApp). Data goes to ./data-replay.
replay: build
	$(BIN) serve -replay fixtures/synthetic.json -data ./data-replay

# Phase 0 spike: links as a new companion device. Session goes to ./data-spike (never commit).
spike:
	go run ./cmd/spike -dir ./data-spike

# Local image for this machine's architecture (compose.yaml's default image).
docker:
	docker build --build-arg VERSION=$$(git describe --tags --always --dirty 2>/dev/null || echo dev) -t wa-readonly-mcp:local .

# Admin CSS: the pinned Tailwind standalone CLI (fetched into ./bin, sha256-checked) compiles the
# utility classes used in internal/admin/templates. The output is committed; CI checks it's current.
css:
	./scripts/tailwind.sh
	bin/tailwindcss -i internal/admin/tailwind.css -o internal/admin/static/style.css --minify
