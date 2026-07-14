.PHONY: build test vet fmt-check lint e2e

build:
	go build -o bin/knight ./cmd/knight

test:
	go test ./...

vet:
	go vet ./...

fmt-check:
	test -z "$$(gofmt -l .)"

lint: vet fmt-check

e2e:
	go test -tags e2e ./e2e/...
