.PHONY: dist package

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

dist:
	@test "$$(go env GOOS)" = linux && test "$$(go env GOARCH)" = amd64 || { echo "This release target requires Linux amd64"; exit 1; }
	go test ./...
	mkdir -p dist
	CGO_ENABLED=1 go build -trimpath -buildvcs=false -ldflags="-s -w -X arcanelionfish/internal/bot.Version=$(VERSION)" -o dist/arcanelionfish ./cmd/bot
	$(MAKE) package

# CI also uses this target with the binary extracted from the tested image.
package:
	test -x dist/arcanelionfish
	tar -czf dist/arcanelionfish-linux-amd64.tar.gz -C dist arcanelionfish -C .. .env.example README.md LICENSE
	cd dist && sha256sum arcanelionfish-linux-amd64.tar.gz > SHA256SUMS
