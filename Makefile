GO ?= go
FUZZTIME ?= 30s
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

# fuzz runs every Fuzz target of every package for $(FUZZTIME).
fuzz:
	@set -e; for p in $$($(GO) list ./...); do \
	  for t in $$($(GO) test -list '^Fuzz' $$p | grep '^Fuzz' || true); do \
	    $(GO) test -run '^$$' -fuzz "^$$t$$" -fuzztime $(FUZZTIME) $$p; done; done

bench:
	$(GO) test -run '^$$' -bench . -benchmem ./...

vuln:
	govulncheck ./...

fixtures:
	$(GO) run ./internal/cmd/udfskel -images "$(IMAGES)" -out testdata

check: fmt-check vet lint test vuln
