# Reports of vendor tools

Reports for the tests of `internal/impl/reports` (#90), about the design
in `testdata/fpga/slow`. All of them are **synthetic**: written by hand
from the public documentation of the formats, with made-up numbers. No
tool wrote them, and nothing here is copied from one. Never add a file
of a vendor.

| File | Stands for |
| --- | --- |
| `quartus/slow.sta.rpt` | the timing report of Quartus Prime |
| `quartus/slow.paths.rpt` | `report_timing -detail full_path -file` |
| `quartus/slow.fit.rpt` | the fitter report |
| `gowin/slow_tr_content.html` | the timing report of Gowin EDA |
| `gowin/slow.rpt.html` | its place and route report |
