.PHONY: test build-local build-freebsd build-freebsd-arm64 package package-arm64 clean

ARCH ?= amd64
DIST_DIR := dist
BINARY_FREEBSD := $(DIST_DIR)/probelinkd-freebsd-$(ARCH)
TARBALL := $(DIST_DIR)/opnsense-probelink-freebsd-$(ARCH).tar.gz

test:
	go test -race -v ./...

build-local:
	mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $(DIST_DIR)/probelinkd-local ./cmd/probelinkd

build-freebsd:
	mkdir -p $(DIST_DIR)
	GOOS=freebsd GOARCH=$(ARCH) CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $(BINARY_FREEBSD) ./cmd/probelinkd

build-freebsd-arm64:
	$(MAKE) ARCH=arm64 build-freebsd

package: build-freebsd
	COPYFILE_DISABLE=1 tar --no-xattrs --exclude='.DS_Store' --exclude='plugin-probe/usr/local/bin/probelinkd' -czf $(TARBALL) \
		$(BINARY_FREEBSD) \
		plugin-probe \
		scripts/install-opnsense.sh \
		scripts/uninstall-opnsense.sh
	@echo "Pacote pronto em: $(TARBALL)"

package-arm64:
	$(MAKE) ARCH=arm64 package

clean:
	rm -rf $(DIST_DIR) plugin-probe/usr/local/bin/probelinkd
