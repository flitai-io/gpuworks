# gpuworks-app-references: the first-party apps of the gpuworks platform.
# `make help` lists the targets; the README documents them.

SHELL := /bin/bash
.DEFAULT_GOAL := help

# The platform's `gpuworks` binary, which lints apps and builds the app index.
GPUWORKS ?= .platform/bin/gpuworks
# A checkout of the gpuworks repository: the pinned commit is built from it.
PLATFORM_SRC ?= ../gpuworks
# Where `release=` in platform.pin downloads the binary from (no default: the
# release channel is not decided yet).
PLATFORM_RELEASE_URL ?=
# `make index`: where the index goes, and the last published index (a
# directory or bundle) whose versions the new one keeps.
INDEX_OUT ?= index
INDEX_BASE ?=
BUNDLE ?= index.tar.gz
# Extra flags for `go test`.
GOTESTFLAGS ?=

PIN_COMMIT := $(strip $(shell sed -n 's/^commit=//p' platform.pin))
PIN_RELEASE := $(strip $(shell sed -n 's/^release=//p' platform.pin))

# One entry per app: its name (the name in compose.yaml) and its directory.
APPS := acceptance evalscope hello
dir_acceptance := acceptance
dir_evalscope := evalscope
dir_hello := examples/hello

# Image references come from each compose file's first image line.
image_of = $(shell sed -n 's/^    image: *//p' $(1)/compose.yaml | head -1)

GOTEST := GOWORK=off go test $(GOTESTFLAGS)

# make print-image-<app>: the image reference of an app's compose file.
print-image-%:
	@echo $(call image_of,$(dir_$*))

.PHONY: help platform lint test index bundle check-contracts vendor-contracts test-sdk
.PHONY: $(addprefix lint-,$(APPS)) $(addprefix test-,$(APPS)) $(addprefix image-,$(APPS))

help:
	@echo "targets:"
	@echo "  platform             build the gpuworks binary from platform.pin (into .platform/bin)"
	@echo "  lint                 gpuworks app lint on every app            (lint-<app> for one)"
	@echo "  test                 sdk and every app's tests                 (test-sdk, test-<app> for one)"
	@echo "  image-<app>          docker build of one app's image, never pushed"
	@echo "  index                build and verify the app index into $(INDEX_OUT)/ (INDEX_BASE=<last index>)"
	@echo "  bundle               the index as $(BUNDLE)"
	@echo "  check-contracts      sdk/go/CONTRACTS against the platform source at platform.pin"
	@echo "  vendor-contracts     refresh sdk/go's vendored platform files from PLATFORM_SRC at platform.pin"
	@echo "apps: $(APPS)"

# ---- the platform binary -------------------------------------------------------------------

platform: .platform/bin/gpuworks

.platform/bin/gpuworks: platform.pin
	@mkdir -p .platform/bin
ifeq ($(PIN_RELEASE),)
	@test -n "$(PIN_COMMIT)" || { echo "platform.pin has neither commit= nor release="; exit 1; }
	@git -C "$(PLATFORM_SRC)" rev-parse --git-dir > /dev/null 2>&1 || { echo "PLATFORM_SRC=$(PLATFORM_SRC) is not a gpuworks checkout; clone the gpuworks repository there or set PLATFORM_SRC"; exit 1; }
	rm -rf .platform/src && mkdir -p .platform/src
	git -C "$(PLATFORM_SRC)" archive "$(PIN_COMMIT)" | tar -x -C .platform/src
	cd .platform/src && CGO_ENABLED=0 go build -o ../bin/gpuworks ./cmd/gpuworks
else
	@test -n "$(PLATFORM_RELEASE_URL)" || { echo "platform.pin names release $(PIN_RELEASE); set PLATFORM_RELEASE_URL to the URL of that release's gpuworks binary (the release channel is an open decision, see the README)"; exit 1; }
	curl -fL --retry 3 -o .platform/bin/gpuworks "$(PLATFORM_RELEASE_URL)"
	chmod +x .platform/bin/gpuworks
endif

# ---- lint ------------------------------------------------------------------------------------------

lint: $(addprefix lint-,$(APPS))

define lint_rule
lint-$(1): $$(GPUWORKS)
	$$(GPUWORKS) app lint $(dir_$(1))
endef
$(foreach a,$(APPS),$(eval $(call lint_rule,$(a))))

# ---- tests -----------------------------------------------------------------------------------------
# Each module is tested on its own (GOWORK=off): an app builds against sdk/go
# through its replace directive, as the image build does.

test: test-sdk $(addprefix test-,$(APPS))

test-sdk:
	cd sdk/go && $(GOTEST) ./...

test-acceptance:
	cd acceptance && $(GOTEST) ./...

# TestTutorialQuotesTheApp holds the platform's tutorial to the app's code, and
# the tutorial is in the gpuworks repository: it runs when GPUWORKS_PLATFORM_SRC
# names a checkout of it (make test-hello GPUWORKS_PLATFORM_SRC=../gpuworks)
# and is skipped otherwise.
test-hello:
	@test -n "$$GPUWORKS_PLATFORM_SRC" || echo "hello: TestTutorialQuotesTheApp will SKIP (GPUWORKS_PLATFORM_SRC is not set)"
	cd examples/hello && $(GOTEST) ./...

# The compose file's Go test always runs. The Python suite needs the image's
# environment (evalscope and the studio's dependencies); it runs here only when
# pytest and evalscope import, and is skipped, loudly, otherwise. The
# TypeScript suite (npm ci && npm test in evalscope/studio) is part of the
# image build and is not run here.
test-evalscope:
	cd evalscope && $(GOTEST) .
	@if python3 -c 'import pytest, evalscope' 2>/dev/null; then \
	  cd evalscope/studio_service && python3 -m pytest -q -p no:cacheprovider tests; \
	else \
	  echo "evalscope: Python tests SKIPPED (pytest and evalscope are not importable here; the image build runs them)"; \
	fi

# ---- images (built, never pushed) ----------------------------------------------------------

image-acceptance:
	docker build -f acceptance/Dockerfile -t $(call image_of,acceptance) .

image-hello:
	docker build -t $(call image_of,examples/hello) examples/hello

# EvalScope's image is built by its build.sh from an upstream source archive
# (downloaded unless EVALSCOPE_SRC points at one); the tag is the compose file's.
image-evalscope:
	cd evalscope && ./build.sh "$$(echo '$(call image_of,evalscope)' | sed 's/.*://; s/-r[0-9][0-9]*$$//')" '$(call image_of,evalscope)'

# ---- the app index -------------------------------------------------------------------------------

index: $(GPUWORKS)
	@test "$(INDEX_BASE)" != "$(INDEX_OUT)" || { echo "INDEX_BASE must not be INDEX_OUT: the output is rebuilt from scratch"; exit 1; }
	rm -rf $(INDEX_OUT)
	$(GPUWORKS) app index build . --out $(INDEX_OUT) $(if $(INDEX_BASE),--base $(INDEX_BASE))
	$(GPUWORKS) app index verify $(INDEX_OUT)

bundle: $(GPUWORKS)
	@test "$(INDEX_BASE)" != "$(INDEX_OUT)" || { echo "INDEX_BASE must not be INDEX_OUT: the output is rebuilt from scratch"; exit 1; }
	rm -rf $(INDEX_OUT) $(BUNDLE)
	$(GPUWORKS) app index build . --out $(INDEX_OUT) --bundle $(BUNDLE) $(if $(INDEX_BASE),--base $(INDEX_BASE))
	$(GPUWORKS) app index verify $(BUNDLE)

# ---- the platform contracts the sdk vendors -------------------------------------------

check-contracts:
	@test -n "$(PIN_COMMIT)" || { echo "platform.pin has no commit="; exit 1; }
	@set -o pipefail; fail=0; \
	while read -r sum rel src; do \
	  case "$$sum" in ''|'#'*|platform-*) continue ;; esac; \
	  want="$$(git -C "$(PLATFORM_SRC)" show "$(PIN_COMMIT):$$src" 2>/dev/null | sha256sum | cut -d' ' -f1)"; \
	  if [ "$$want" != "$$sum" ]; then echo "differs from the platform at $(PIN_COMMIT): sdk/go/$$rel ($$src)"; fail=1; fi; \
	done < sdk/go/CONTRACTS; \
	listed="$$(sed -n 's/^platform-commit: //p' sdk/go/CONTRACTS)"; \
	if [ "$$listed" != "$(PIN_COMMIT)" ]; then echo "note: CONTRACTS was taken at $$listed, platform.pin names $(PIN_COMMIT)"; fi; \
	if [ $$fail -ne 0 ]; then echo "run 'make vendor-contracts' (or re-run the extraction) and commit the result"; exit 1; fi; \
	echo "sdk/go/CONTRACTS matches the platform at $(PIN_COMMIT)"

vendor-contracts:
	@test -n "$(PIN_COMMIT)" || { echo "platform.pin has no commit="; exit 1; }
	scripts/vendor-contracts.sh "$(PLATFORM_SRC)" "$(PIN_COMMIT)"
