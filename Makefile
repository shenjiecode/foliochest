.PHONY: build web test check package installers

web:
	npm --prefix web ci --no-audit --no-fund
	npm --prefix web run build

build: web
	CGO_ENABLED=0 go build -trimpath -o bin/foliochest ./cmd/foliochest

package: web
	go run ./tools/package

# macOS 主机构建 .app/.dmg；其他主机构建 Windows NSIS 与 Linux DEB/RPM。
ifeq ($(shell uname -s),Darwin)
INSTALLER_TARGETS := darwin/arm64,darwin/amd64
else
INSTALLER_TARGETS := windows/amd64,linux/amd64,linux/arm64
endif

installers: web
	go run ./tools/package -installers -targets $(INSTALLER_TARGETS)

test: web
	npm --prefix web test
	go test ./...

check: web
	npm --prefix web run check
	npm --prefix web test
	go vet ./...
	go test -race ./...
