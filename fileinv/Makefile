BINARY  := fileinv
VERSION := 1.0.0
LDFLAGS := -s -w -X main.version=$(VERSION)
DIST    := dist

.PHONY: all build build-x86_64 build-all-x86_64 test clean

all: build-x86_64

build:
	go build -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY) ./cmd/fileinv

build-x86_64:
	@mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY)-linux-x86_64 ./cmd/fileinv

build-all-x86_64:
	@mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY)-linux-x86_64       ./cmd/fileinv
	CGO_ENABLED=0 GOOS=darwin  GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY)-darwin-x86_64      ./cmd/fileinv
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY)-windows-x86_64.exe ./cmd/fileinv

test:
	go test -v -race ./...

clean:
	rm -rf $(DIST)
