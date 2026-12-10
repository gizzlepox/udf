# References

The code follows the documents below and nothing else. Every parsed structure
cites its clause in its doc comment, using the notation in "Citation
convention". The documents are not copied into this repository: the ECMA-167
PDF carries no redistribution grant, and for consistency none of the others is
vendored either. Obtain them from the sources given; the SHA-256 values
identify the exact files the design and the citations were checked against.

## Normative

| Document | Edition | Used for | Source |
|---|---|---|---|
| ECMA-167, Volume and File Structure for Write-Once and Rewritable Media using Non-Sequential Recording for Information Interchange | 3rd edition, June 1997 (150 pages) | Everything below the UDF profile: Part 1 primitives, Part 2 volume recognition, Part 3 volume structure, Part 4 file structure | https://ecma-international.org/publications-and-standards/standards/ecma-167/ |
| ECMA TR/112 Part 3, Universal Disk Format specification revision 2.50 | 1st edition, December 2023 (226 pages) | UDF 2.50 profile: metadata partition, revision rules, all "UDF 2.50" citations | https://ecma-international.org/publications-and-standards/technical-reports/ecma-tr-112/ |
| ECMA TR/112 Part 7, Universal Disk Format specification revision 1.02 | 1st edition, December 2023 (120 pages) | UDF 1.02 profile (DVD-Video), all "UDF 1.02" citations | as above |
| ECMA TR/112 Part 1, General | 1st edition, December 2023 (14 pages) | Revision history: what each revision adds (5, "UDF specification") | as above |

OSTA published UDF 2.50 as `udf250.pdf` (revision 2.50, April 15, 2003,
165 pages). TR/112 Part 3 reproduces it with identical section numbers; either
may be used for "UDF 2.50" citations.

## Consulted for the revision policy only

| Document | Edition | Used for |
|---|---|---|
| ECMA TR/112 Part 2, UDF revision 2.60 | 1st edition, December 2023 | Confirms 2.60 adds only pseudo overwrite (VAT based) over 2.50 |
| ECMA TR/112 Part 4, UDF revision 2.01 | 1st edition, December 2023 | Real-time files (file type 249) |
| ECMA TR/112 Part 5, UDF revision 2.00 | 1st edition, December 2023 | Named streams, Extended File Entry in the UDF profile |
| ECMA TR/112 Part 6, UDF revision 1.50 | 1st edition, December 2023 | Virtual and sparable partitions (unsupported here) |
| ECMA TR/112 Part 8, Secure UDF 1.00 | 1st edition, December 2023 | Not supported; listed for completeness |
| ECMA-119, Information processing, Volume and file structure of CDROM | 6th edition, December 2025 | Only to recognise `CD001` descriptors of a UDF bridge volume (ECMA-167 2/8.3.1.1); ISO 9660 itself is not read |

Standards referenced by ECMA-167 and needed to read it: ITU-T V.41 (the CRC
polynomial of 3/7.2.6), The Unicode Standard 2.0 (OSTA CS0, UDF 2.50 2.1.1),
ISO/IEC 9945-1 (file types and permission semantics of 4/14.6.6 and 4/14.9.5).

## File checksums

```
6efe0f591e21da2b17288076b2653dc616800bdc94f83e74acba9279c84c34b7  ECMA-167_3rd_edition_june_1997.pdf
416929a76480f8ab969a8e8d08484ee813e6ab21ecb07559f93a528abc1c1f1f  ECMA_TR-112-1_1st_edition_december_2023.pdf
fe3e2cf2f62092a4ee8299813bdbbfc0eed873c631811245931b811a72b45020  ECMA_TR-112-2_1st_edition_december_2023.pdf
614c51e15846cb268f8d6e1dac39b9323f05ef317157cc8f8b40effe10c4f159  ECMA_TR-112-3_1st_edition_december_2023.pdf
6be7af504b07ebc406b01d8a6975458a7cbda360da6057afcf914cb42b32b0f8  ECMA_TR-112-4_1st_edition_december_2023.pdf
5addcc75dd9b27263d3cf70c59805dbae867d04f7660323d45f77e305859d93f  ECMA_TR-112-5_1st_edition_december_2023.pdf
fb535633071ad5f90dbf33a3efa506818db544ecfb84aa924c1a486d49928940  ECMA_TR-112-6_1st_edition_december_2023.pdf
95a77cf9a4b457b7258cdb73b4bd5ff17931119db3701ee9f6bdcbb675d543f6  ECMA_TR-112-7_1st_edition_december_2023.pdf
8269904ef6f15c4068233abc00ccddf61276c269073da35c8dda915d86d10718  ECMA_TR-112-8_1st_edition_december_2023.pdf
82866362c09489833be36bb073b00a15bdae8b34ea9450aebf552c0756251ea1  ECMA-119_6th_edition_december_2025.pdf
1bd51f4bec47cb3e7fb9bd0587c96463c1ab83c86d39e6bfb5b03a8a6f28d162  udf250.pdf
```

Text extraction for reading and grepping: `pdftotext -layout <file>.pdf`
into a scratch directory outside the repository.

## Citation convention

- `ECMA-167 p/c`: ECMA-167 3rd edition, Part p, clause c. Example:
  `ECMA-167 4/14.9` is the File Entry. Part 3 and Part 4 both have a
  clause 7.2 (descriptor tag); the part number is never omitted.
- `UDF 2.50 s`: TR/112 Part 3 (or OSTA udf250.pdf), section s. Example:
  `UDF 2.50 2.2.13`.
- `UDF 1.02 s`: TR/112 Part 7, section s. Cited where 1.02 differs from 2.50
  or where a structure is 1.02 only.
- A doc comment of a parsed structure names the ECMA clause first and the UDF
  section that restricts it second, for example
  `// FileEntry is a File Entry (ECMA-167 4/14.9; UDF 2.50 2.3.6).`
- A verification error names the clause whose text it enforces (see
  `CorruptError.Section` in docs/design.md).

## Where the code follows which text

| Code (see docs/design.md, "Package layout") | Clauses |
|---|---|
| `internal/crc` | ECMA-167 3/7.2.6 and 4/7.2.6 (CRC-ITU-T), UDF 2.50 6.5 |
| `internal/cs0` | ECMA-167 1/7.2.1, 1/7.2.12; UDF 2.50 2.1.1 to 2.1.3, 2.3.4.2, 4.2.2.1, 4.2.2.1.5, 6.7.2 |
| `internal/desc` | ECMA-167 1/7.1 to 1/7.4, 2/9, 3/7, 3/9.1, 3/10.1 to 3/10.10, 4/7, 4/14.1 to 4/14.9, 4/14.14, 4/14.16, 4/14.17; UDF 2.50 2.1.4, 2.1.5, 2.2.1 to 2.2.10, 2.2.14, 2.3.1 to 2.3.12 |
| `volume.go` | ECMA-167 2/8.3, 3/8.4, 3/8.8, 3/10.10; UDF 2.50 2.1.7, 2.2.3, 2.2.4, 2.2.6 |
| `partition.go` | ECMA-167 3/8.7, 3/10.5, 3/10.7; UDF 2.50 2.2.8 to 2.2.14 |
| `icb.go`, `extent.go` | ECMA-167 4/8.10, 4/12, 4/14.5 to 4/14.9, 4/14.14, 4/14.17, 4/A.5; UDF 2.50 2.3.5, 2.3.6, 2.3.10, 2.3.11, 6.6 |
| `dir.go` | ECMA-167 4/8.3.1, 4/8.6, 4/14.1, 4/14.4; UDF 2.50 2.3.2, 2.3.4, 3.3.1, 4.2.2.1.5 |
| `fs.go`, `file.go`, `info.go` | ECMA-167 4/8.7, 4/14.6.6, 4/14.6.8, 4/14.9.5, 4/14.16; UDF 2.50 2.1.4.1, 3.3.1.1.2, 3.3.2, 3.3.3 |
