default: build

# Compile the provider into ./bin.
build:
	go build -o bin/terraform-provider-hue .

# Compile and install into $GOBIN (or ~/go/bin), where dev_overrides points.
install:
	go install .

# Unit tests only. Acceptance tests are skipped without TF_ACC.
test:
	go test ./... -count=1

# Acceptance tests: runs the real terraform binary against the fake bridge.
testacc:
	TF_ACC=1 go test ./... -count=1 -v

# Fake bridge for trying the provider by hand.
fakebridge:
	go run ./tools/fakebridge

# Regenerate docs/ from the schema, examples/ and templates/.
docs:
	go generate ./...

# Fails if docs/ is out of date or malformed.
docs-check:
	go tool tfplugindocs validate --provider-name hue

# Block commits that contain a real Hue bridge ID. Run once per clone.
hooks:
	git config core.hooksPath .githooks

check-ids:
	scripts/check-bridge-ids.sh
	scripts/check-bridge-ids.sh --history

fmt:
	gofmt -w .
	terraform fmt -recursive examples

.PHONY: default build install test testacc fakebridge docs docs-check hooks check-ids fmt
