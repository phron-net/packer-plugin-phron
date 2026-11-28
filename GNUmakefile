NAME=phron
BINARY=packer-plugin-${NAME}
COUNT?=1
TEST?=$(shell go list ./...)
HASHICORP_PACKER_PLUGIN_SDK_VERSION?=$(shell go list -m github.com/hashicorp/packer-plugin-sdk | cut -d " " -f2)
PLUGIN_FQN=$(shell grep -E '^module' <go.mod | sed -E 's/module \s*//')

.PHONY: install-packer-sdc generate build dev test testacc plugin-check

install-packer-sdc: ## Install packer-sdc, the SDK's code generator and plugin checker
	@go install github.com/hashicorp/packer-plugin-sdk/cmd/packer-sdc@${HASHICORP_PACKER_PLUGIN_SDK_VERSION}

# The HCL2 specs (*.hcl2spec.go) are generated from the configuration structs
# and are not committed.
generate: install-packer-sdc
	@go generate ./...

build: generate
	@go build -o ${BINARY}

# Install the plugin into Packer's plugin directory as a development build.
dev: generate
	go build -ldflags="-X '${PLUGIN_FQN}/version.VersionPrerelease=dev'" -o ${BINARY}
	packer plugins install --path ${BINARY} "$(shell echo "${PLUGIN_FQN}" | sed 's/packer-plugin-//')"

test: generate
	@go test -race -count $(COUNT) $(TEST) -timeout=3m

# The acceptance test builds and bills a real Custom Operating System.
testacc: dev
	@PACKER_ACC=1 go test -count $(COUNT) -v $(TEST) -timeout=120m

plugin-check: install-packer-sdc build
	@packer-sdc plugin-check ${BINARY}
