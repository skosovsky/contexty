export GOWORK := off
MODULES := $(sort $(patsubst ./%,%,$(shell find . -type d \( -name '.*' ! -name '.' -o -name vendor \) -prune -o -type f -name go.mod -exec dirname {} \;)))

.PHONY: test test-integration test-e2e test-live cover bench fuzz
.PHONY: lint fix modules
.PHONY: release-patch release release-inspect release-resume release-finish release-abandon

.PHONY: vuln matrix
test test-integration test-e2e test-live cover bench fuzz lint vuln:
	@python3 -u scripts/check.py $(patsubst test-%,%,$@) $(MODULES)

matrix:
	@set -e; for target in modules lint test test-integration test-e2e test-live vuln cover fuzz bench; do \
		$(MAKE) --no-print-directory "$$target"; \
	done

# Apply Go fixes, formatting and automatic lint fixes.
fix:
	@for module in $(MODULES); do \
		printf '\n[fix] %s\n' "$$module"; \
		(cd "$$module" && go fix ./... && golangci-lint fmt && golangci-lint run --fix ./...) || exit $$?; \
	done

# List all discovered modules used by tests and releases.
modules:
	@printf '%s\n' $(MODULES)

# Prepare and publish the next patch release after confirmation.
release-patch:
	@./scripts/release.sh patch "$$RELEASE_SOURCE"

# Prepare a breaking release; v2+ requires an import-path migration.
release:
	@./scripts/release.sh break "$$RELEASE_SOURCE"

# Inspect the saved release and remote refs.
release-inspect:
	@./scripts/release.sh inspect

# Resume the saved release without changing its version or candidate.
release-resume:
	@./scripts/release.sh resume

# Archive a successfully published and verified release.
release-finish:
	@./scripts/release.sh finish

release-abandon:
	@./scripts/release.sh abandon

.PHONY: verify-toolchain
verify-toolchain:
	@python3 scripts/toolchain.py
