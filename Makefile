export MACOSX_DEPLOYMENT_TARGET = 13.0
export CGO_CFLAGS = -mmacosx-version-min=13.0
export CGO_LDFLAGS = -mmacosx-version-min=13.0
WAILS = go run github.com/wailsapp/wails/v2/cmd/wails@$(shell go list -m -f '{{.Version}}' github.com/wailsapp/wails/v2)

build:
	$(WAILS) build -skipbindings

test:
	go vet ./... && go test ./...

.PHONY: build test
