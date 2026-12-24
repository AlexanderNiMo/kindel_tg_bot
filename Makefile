LINT_VERSION := v2.15.0
LINTER := bin/tools/$(LINT_VERSION)/golangci-lint
IMAGE := kindle-telegram-bot

.PHONY: build test lint docker

build:
	go build -o bin/bot ./src/cmd/bot

test:
	go test ./...

lint: $(LINTER)
	$(LINTER) run ./...

$(LINTER):
	mkdir -p "$(@D)"
	GOBIN="$(abspath $(@D))" go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(LINT_VERSION)

docker:
	docker build -t $(IMAGE) .
