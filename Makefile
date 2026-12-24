LINT_VERSION := v2.15.0
LINTER := bin/tools/$(LINT_VERSION)/golangci-lint
IMAGE := kindle-telegram-bot
PLATFORMS ?=

.PHONY: build test lint docker docker-test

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
	docker buildx build --load $(if $(PLATFORMS),--platform $(PLATFORMS)) -t $(IMAGE) .

docker-test:
	sh scripts/test-image.sh "$(IMAGE)" "$(PLATFORMS)"
