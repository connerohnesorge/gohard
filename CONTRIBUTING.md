# Contributing

GoHard is licensed under the Mozilla Public License 2.0. Contributions
are accepted under the same license, and each contributor keeps the
copyright to their own work. There is no contributor license agreement.
The Zed extension in `editors/zed` is the one exception: it is
Apache-2.0 (Zed's extension registry does not accept MPL-2.0), and
contributions to it are accepted under that license.

Every commit must carry a `Signed-off-by` line certifying the Developer
Certificate of Origin below. `git commit -s` adds it:

```
Signed-off-by: Your Name <you@example.com>
```

Add your name to [AUTHORS.md](AUTHORS.md) in your first pull request.

## Checks

Every pull request runs the checks in
[scripts/ci](scripts/ci/README.md). Before you push, run at least:

```
bash scripts/ci/lint.sh
bash scripts/ci/format.sh
go test ./...
```

`lint.sh` runs golangci-lint with nearly all of its linters
(`.golangci.yml` says which are off, and why). Fix what it reports. When
a finding is wrong, add `//nolint:<linter> // <reason>` to that line.

Claude Code runs the linters and all the tests by itself: the Stop hook in
`.claude/settings.json` keeps it from ending its turn while one fails.
The first run after a change takes minutes, later ones only test the
packages that changed. To switch it off for yourself, put
`"disableAllHooks": true` in `.claude/settings.local.json`.

## Developer Certificate of Origin

```
Developer Certificate of Origin
Version 1.1

Copyright (C) 2004, 2006 The Linux Foundation and its contributors.

Everyone is permitted to copy and distribute verbatim copies of this
license document, but changing it is not allowed.


Developer's Certificate of Origin 1.1

By making a contribution to this project, I certify that:

(a) The contribution was created in whole or in part by me and I
    have the right to submit it under the open source license
    indicated in the file; or

(b) The contribution is based upon previous work that, to the best
    of my knowledge, is covered under an appropriate open source
    license and I have the right under that license to submit that
    work with modifications, whether created in whole or in part
    by me, under the same open source license (unless I am
    permitted to submit under a different license), as indicated
    in the file; or

(c) The contribution was provided directly to me by some other
    person who certified (a), (b) or (c) and I have not modified
    it.

(d) I understand and agree that this project and the contribution
    are public and that a record of the contribution (including all
    personal information I submit with it, including my sign-off) is
    maintained indefinitely and may be redistributed consistent with
    this project or the open source license(s) involved.

```
