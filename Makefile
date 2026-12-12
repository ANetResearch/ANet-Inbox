# Build, check and package ANet Inbox.
#
#   make build            the binary for this computer, in bin/
#   make check            go vet, the tests, the race detector, gofmt
#   make dist VERSION=V   release binaries for linux/amd64, linux/arm64 and
#                         darwin/arm64 with their SHA256SUMS, in dist/
#   make npm              the npm package anet-inbox-install (a tarball in
#                         dist/), which runs this release's install.sh
#
# Both build files only; they publish nothing. The release workflow
# (.github/workflows/release.yml) runs them for a tag and attaches dist/ to a
# draft release.

GO      ?= go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null | sed 's/^v//')
TARGETS := linux/amd64 linux/arm64 darwin/arm64
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build check dist npm clean

build:
	$(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/anet-inbox ./cmd/anet-inbox

check:
	$(GO) vet ./...
	$(GO) test ./...
	$(GO) test -race ./internal/...
	@test -z "$$(gofmt -l .)" || { gofmt -l .; echo 'gofmt: the files above need formatting'; exit 1; }

dist:
	@case '$(VERSION)' in ''|*[!0-9A-Za-z.-]*) echo 'VERSION must be a release number, for example VERSION=0.3.0'; exit 1;; esac
	rm -rf dist
	mkdir -p dist
	@for t in $(TARGETS); do \
		os=$${t%/*}; arch=$${t#*/}; \
		echo "build $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags '$(LDFLAGS)' \
			-o dist/anet-inbox-$$os-$$arch ./cmd/anet-inbox || exit 1; \
	done
	cp install.sh dist/install.sh
	cd dist && sha256sum anet-inbox-* install.sh > SHA256SUMS
	@cat dist/SHA256SUMS

# The package carries install.sh and nothing else of the release: no
# binary, no dependencies, no install scripts.
npm:
	@v=$$(sed -n 's/^VERSION=//p' install.sh); \
	grep -q "\"version\": \"$$v\"" npm/package.json || { echo "npm/package.json does not carry install.sh's version $$v"; exit 1; }
	@! grep -q '"scripts"\|"dependencies"' npm/package.json || { echo 'npm/package.json must have no scripts and no dependencies'; exit 1; }
	mkdir -p dist
	cp install.sh LICENSE npm/
	cd npm && npm pack --offline --no-update-notifier --pack-destination ../dist; s=$$?; rm -f install.sh LICENSE; exit $$s

clean:
	rm -rf bin dist
