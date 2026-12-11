# udf

A read-only Go library for the Universal Disk Format (UDF), the file system of
DVD and Blu-ray discs. It opens a disc image through an `io.ReaderAt` and
exposes it as an `io/fs` file system. Every structure is parsed and verified
as written in ECMA-167 3rd edition and the UDF specification (ECMA TR/112).

Status: designed, not yet implemented. See [docs/design.md](docs/design.md)
for the design and [docs/plan.md](docs/plan.md) for the implementation plan.
The standards the code follows are listed in
[docs/references.md](docs/references.md).

Module path: `github.com/gizzlepox/udf`. Standard library only.

## Development

Make targets:

- `make fmt` and `make fmt-check`: format with gofumpt, or fail when files differ.
- `make vet`: `go vet ./...`.
- `make lint`: golangci-lint with `.golangci.yml`.
- `make test`: all tests with the race detector.
- `make test-real IMAGES=...`: tests against real disc images (env gated).
- `make fuzz [FUZZTIME=30s] [FUZZMINIMIZETIME=1s]`: every fuzz target of every package. The FuzzOpenSynthetic corpus is not committed (too large), so plain `go test` replays only its in-code seeds.
- `make bench`: benchmarks.
- `make vuln`: govulncheck (needs network).
- `make fixtures IMAGES=...`: regenerate skeleton fixtures into `testdata`.
- `make check`: fmt-check, vet, lint, test and vuln.

## License

GPL-3.0, see [LICENSE](LICENSE).
