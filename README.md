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

## License

GPL-3.0, see [LICENSE](LICENSE).
