.PHONY: dist package

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

dist:
	@test "$$(go env GOOS)" = linux && test "$$(go env GOARCH)" = amd64 || { echo "This release target requires Linux amd64"; exit 1; }
	go test ./...
	mkdir -p dist
	CGO_ENABLED=1 go build -trimpath -buildvcs=false -ldflags="-s -w -X goferry/internal/bot.Version=$(VERSION)" -o dist/goferry ./cmd/bot
	$(MAKE) package

# CI also uses this target with the binary extracted from the tested image.
package:
	test -x dist/goferry
	tar -czf dist/goferry-linux-amd64.tar.gz -C dist goferry -C .. .env.example README.md LICENSE
	cd dist && sha256sum goferry-linux-amd64.tar.gz > SHA256SUMS
