# Third-party data in GoHard

GoHard is MPL-2.0. The files below hold data derived from other
projects (#83); each keeps the terms of its source, and its header names
the source version and licence.

| File | Source | Licence | Notice |
| --- | --- | --- | --- |
| `internal/parts/data/ice40.txt` | the icebox chip database of [Project IceStorm](https://github.com/YosysHQ/icestorm) | ISC | [icestorm.txt](icestorm.txt) |
| `internal/parts/data/ecp5.txt` | [prjtrellis-db](https://github.com/YosysHQ/prjtrellis-db) | CC0-1.0 | none needed |
| `internal/parts/data/boards.txt` | [amaranth-boards](https://github.com/amaranth-lang/amaranth-boards) | BSD-2-Clause | [amaranth-boards.txt](amaranth-boards.txt) |

ISC and BSD-2-Clause allow redistribution of derived data with the
notice kept; CC0-1.0 puts prjtrellis-db in the public domain.

GoHard ships no Gowin pin table. [Project Apicula](https://github.com/YosysHQ/apicula)
is MIT, but its database is made by running the Gowin tools, and whether
tables derived that way may be redistributed is not decided (#83).
GoHard reads the database of the Apicula the user has installed instead
(`targets.<name>.chipdb` in `gohard.yaml`). The Gowin entries of
`boards.txt` are board schematics from amaranth-boards, not Apicula data.

The bundled `std` and `ieee` sources have their own notice in
[internal/stdlib/LICENSE](../../internal/stdlib/LICENSE).
