# Changelog

## Unreleased

- Add `File.Extents`, which reports where the data of a file lies in the image.
- Add opt-in reading of real-time file data through `ReadRealTimeFiles` and
  the `udfls -real-time` flag.
- Add the `udfls` command for listing UDF images, showing volume information,
  copying a file to standard output, and calculating SHA-256 hashes.
- Document supported revisions, partition maps, limits, errors and development.
- Validate file reads against 14 local DVD and Blu-ray images.
