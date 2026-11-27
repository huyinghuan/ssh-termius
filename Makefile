VERSION ?= 0.1.0
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test race vet run clean npm-build

build:
	mkdir -p bin
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/sshtui ./cmd/sshtui

npm-build:
	sh scripts/build-npm.sh

test:
	go test ./...

race:
	go test -race ./...

vet:
	go vet ./...

run:
	go run ./cmd/sshtui

clean:
	rm -rf bin dist
