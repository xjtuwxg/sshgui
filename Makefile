VERSION ?= 0.0.0-dev
NFPM = go run github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.2

.PHONY: dist test clean

# Builds everything a release consists of into dist/.
dist: clean dist/sshgui_arm64.deb dist/sshgui_amd64.deb
	cp install.sh dist/
	cd dist && shasum -a 256 *.deb > SHA256SUMS

dist/sshgui-linux-%:
	CGO_ENABLED=0 GOOS=linux GOARCH=$* go build -trimpath \
		-ldflags "-s -w -X main.version=$(VERSION)" -o $@ .

dist/sshgui_%.deb: dist/sshgui-linux-%
	ARCH=$* VERSION=$(VERSION) $(NFPM) package -f packaging/nfpm.yaml -p deb -t $@

test:
	go vet ./...
	go test ./...

clean:
	rm -rf dist
