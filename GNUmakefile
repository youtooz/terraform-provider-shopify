default: fmt lint install generate

build:
	go build -v ./...

install: build
	go install -v ./...

lint:
	golangci-lint run

generate:
	cd tools; go generate ./...

fmt:
	gofmt -s -w -e .

test:
	go test -v -cover -timeout=120s -parallel=10 ./...

testacc:
	TF_ACC=1 go test -count=1 -v -cover -timeout 120m ./...

release-binaries:
	@test -n "$(VERSION)" || (echo "Set VERSION=x.y.z" >&2; exit 1)
	mkdir -p dist
	for target in "linux amd64" "linux arm64" "darwin arm64"; do \
		set -- $$target; \
		CGO_ENABLED=0 GOOS=$$1 GOARCH=$$2 go build -trimpath \
			-ldflags="-s -w -X main.version=$(VERSION) -X main.commit=$$(git rev-parse --short HEAD)" \
			-o "dist/terraform-provider-shopify-$$1-$$2" .; \
	done
	(cd dist && shasum -a 256 terraform-provider-shopify-* > SHA256SUMS)

.PHONY: fmt lint test testacc build install generate release-binaries
