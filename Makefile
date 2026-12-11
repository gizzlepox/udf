GO ?= go
FUZZTIME ?= 30s
FUZZMINIMIZETIME ?= 1s
IMAGES ?=

.PHONY: fmt fmt-check vet lint test test-real fuzz bench vuln fixtures check

fmt:
	gofumpt -w .

fmt-check:
	@test -z "$$(gofumpt -l .)" || { gofumpt -l .; exit 1; }

vet:
	$(GO) vet ./...

lint:
	golangci-lint run ./...

test:
	$(GO) test -race -count=1 ./...

test-real:
	UDF_REAL_IMAGES="$(IMAGES)" $(GO) test -run TestRealImages -count=1 -timeout 4h -v .

# fuzz runs every Fuzz target of every package for $(FUZZTIME). Minimizing
# is capped at $(FUZZMINIMIZETIME): the FuzzOpenSynthetic seeds are 600 KB and
# more, and minimizing them would stall the run. Its generated corpus is not
# committed (too large), so plain go test replays only its in-code seeds.
fuzz:
	@set -e; for p in $$($(GO) list ./...); do \
	  for t in $$($(GO) test -list '^Fuzz' $$p | grep '^Fuzz' || true); do \
	    $(GO) test -run '^$$' -fuzz "^$$t$$" -fuzztime $(FUZZTIME) -fuzzminimizetime $(FUZZMINIMIZETIME) $$p; done; done

bench:
	$(GO) test -run '^$$' -bench . -benchmem ./...

vuln:
	govulncheck ./...

fixtures:
	$(GO) run ./internal/cmd/udfskel -images "$(IMAGES)" -out testdata

check: fmt-check vet lint test vuln
