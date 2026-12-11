# udf

`udf` is a read-only Go library for Universal Disk Format (UDF) disc images,
the file system used by DVD and Blu-ray discs. It opens an image through an
`io.ReaderAt` and exposes its default file set as an `io/fs` file system. The
parser follows ECMA-167 3rd edition and UDF revisions 1.02, 1.50, 2.00, 2.01,
2.50 and 2.60. It uses only the Go standard library.

## Install

```sh
go get github.com/gizzlepox/udf
```

## Read a file

```go
img, err := os.Open("disc.iso")
if err != nil {
    return err
}
defer img.Close()

st, err := img.Stat()
if err != nil {
    return err
}
volume, err := udf.Open(img, st.Size())
if err != nil {
    return err
}

err = fs.WalkDir(volume, ".", func(name string, entry fs.DirEntry, err error) error {
    if err != nil {
        return err
    }
    fmt.Println(name)
    return nil
})
if err != nil {
    return err
}

f, err := volume.OpenFile("VIDEO_TS/VTS_01_1.VOB")
if err != nil {
    return err
}
buf := make([]byte, 4096)
n, err := f.ReadAt(buf, 0) // random access; io.EOF is normal at end of file
_ = n
return err
```

`FS.OpenFile` returns a `*udf.File` with `ReadAt`, `Read`, `Seek` and
`WriteTo`. File sizes are 64-bit, and reads can span multiple allocation
extents. `FS.VolumeInfo` returns the volume identifiers, UDF revision and
recording information.

## Supported volumes

| UDF revision | Partition maps | Notes |
|---|---|---|
| 1.02 | Type 1 physical | Proven against eight real DVD images |
| 1.50 | Type 1 physical and Metadata Partition | Virtual and sparable partitions are unsupported |
| 2.00, 2.01 | Type 1 physical and Metadata Partition | Streams and extended attributes are ignored; file type 249 data is unsupported by default |
| 2.50 | Type 1 physical and Metadata Partition | Proven against six real Blu-ray images |
| 2.60 | Type 1 physical and Metadata Partition | Pseudo overwrite through a virtual partition is unsupported |

The library reads the default file set and supports the Type 1 physical
partition and UDF Metadata Partition. It does not read virtual or sparable
partitions, multi-volume sets, Secure UDF, or real-time file data (file type
249) by default. Call `udf.Open(r, size, udf.ReadRealTimeFiles())` to opt in to
reading that data from a raw image. Other unsupported structures return a
typed error. See the package documentation and
[docs/references.md](docs/references.md) for details.

The image must use 2048-byte logical sectors. The library never writes to the
image. Volume structure reads are cached with bounded memory; keep the image
unchanged while an `FS` is in use. Operations are safe for concurrent use if
the underlying `io.ReaderAt` is.

## Errors

`udf.Open` returns an error matching `udf.ErrNotUDF` for a non-UDF image. A
volume that violates a required standard rule returns `*udf.CorruptError`
(matching `udf.ErrCorrupt`), with the relevant clause. A valid feature the
library does not implement returns `*udf.UnsupportedError` (matching
`errors.ErrUnsupported`). I/O errors from the image reader are wrapped and
preserved.

## `udfls`

The `udfls` command lists paths and sizes, prints volume information, copies
one file to standard output, or adds SHA-256 hashes:

```sh
go run ./cmd/udfls disc.iso
go run ./cmd/udfls -sha256 disc.iso VIDEO_TS
go run ./cmd/udfls -info disc.iso
go run ./cmd/udfls -real-time disc.iso
go run ./cmd/udfls -cat VIDEO_TS/VIDEO_TS.IFO disc.iso
```

Listing output is depth first, with tab-separated path, size and optional
hash columns. Paths after the image restrict the listing to those subtrees.
The `-real-time` flag opts in to reading file type 249 data. Exit status is 0
for success, 1 for an image or read error, and 2 for invalid usage. Errors are
written to standard error.

## Development

- `make fmt` / `make fmt-check`: format or check formatting with gofumpt.
- `make vet`, `make lint`, `make test`: static checks and race-enabled tests.
- `make check`: formatting, vet, lint, tests and vulnerability scan.
- `make test-real IMAGES="..."`: run the environment-gated real-image test.
- `make fixtures IMAGES="..."`: regenerate skeleton fixtures.
- `make fuzz`: fuzz every target; set `FUZZTIME` and `FUZZMINIMIZETIME` to adjust durations.
- `make bench`: run benchmarks.

Small synthetic images are built in tests with `internal/udftest`. The real
image test uses local image paths supplied through `UDF_REAL_IMAGES`; no disc
images are included. The tests use synthetic images, fuzz corpora, skeleton
fixtures, and optional local real-image checks.

## References

The normative standards, editions, source links, checksums and citation
convention are listed in [docs/references.md](docs/references.md).

## License

GPL-3.0, see [LICENSE](LICENSE).
