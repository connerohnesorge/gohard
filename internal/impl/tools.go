package impl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/env"
)

// Pinned are the versions of the `.#fpga` shell of flake.nix, which
// GoHard's recordings are made with (tools/oracle). Another version
// builds, but a different version gives different bitstreams, so impl
// warns (impl/tool-version).
var Pinned = map[string]string{
	"ecppack":            "1.4-12-ge821bcb",
	"ghdl":               "6.1.0",
	"ghdl-plugin":        "yosys-ghdl-0-unstable-2025-05-23",
	"gowin_pack":         "python3.14-apycula-0.35",
	"icepack":            "icestorm-0-unstable-2025-06-03",
	"nextpnr-ecp5":       "0.11.1",
	"nextpnr-himbaechel": "0.11.1",
	"nextpnr-ice40":      "0.11.1",
	"yosys":              "0.72+post (git sha1 v0.72)",
}

// versionQuery is how a program reports its version. icepack and
// gowin_pack have no way to.
type versionQuery struct {
	args []string
	re   *regexp.Regexp
}

var nextpnrVersion = versionQuery{[]string{"--version"},
	regexp.MustCompile(`\(Version ([^)\s]+)\)`)}

var versionQueries = map[string]versionQuery{
	"ecppack": {[]string{"--version"},
		regexp.MustCompile(`Version (\S+)`)},
	"ghdl": {[]string{"--version"},
		regexp.MustCompile(`^GHDL (\S+)`)},
	"nextpnr-ecp5":       nextpnrVersion,
	"nextpnr-himbaechel": nextpnrVersion,
	"nextpnr-ice40":      nextpnrVersion,
	"yosys": {[]string{"-V"},
		regexp.MustCompile(`Yosys ([^,)]+)`)},
}

// identify returns the version of the program at file: what it reports,
// else the name of the Nix package the file is in, else the hash of the
// file itself, so a record never says less than which program ran.
func identify(ctx context.Context, e env.Env, name, file string,
	timeout time.Duration,
) (string, error) {
	if q, ok := versionQueries[name]; ok {
		res, err := e.Executor.Run(ctx, env.Command{Path: file,
			Args: q.args, Timeout: timeout})
		if err != nil {
			return "", err
		}
		out := slices.Concat(res.Stdout, res.Stderr)
		if m := q.re.FindSubmatch(out); m != nil {
			v := strings.TrimSpace(string(m[1]))
			if name == "yosys" && strings.Contains(v, "(") {
				v += ")" // the banner goes on with the compiler
			}
			return v, nil
		}
	}
	resolved := resolve(e.FS, file)
	if pkg := storePackage(resolved); pkg != "" {
		return pkg, nil
	}
	f, err := e.FS.Open(resolved)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// pluginVersion identifies the GHDL plugin next to the Yosys program at
// file.
func pluginVersion(e env.Env, file string) (string, error) {
	so := filepath.Join(filepath.Dir(filepath.Dir(resolve(e.FS, file))),
		"share", "yosys", "plugins", "ghdl.so")
	if _, err := e.FS.Lstat(so); err != nil {
		return "", errors.New( //nolint:staticcheck // Yosys is a name
			"Yosys has no ghdl plugin")
	}
	if pkg := storePackage(resolve(e.FS, so)); pkg != "" {
		return pkg, nil
	}
	return "unknown", nil
}

// resolve follows the symbolic links of the last element of file.
func resolve(fsys env.FS, file string) string {
	for range 40 {
		to, err := fsys.Readlink(file)
		if err != nil {
			return file
		}
		file = env.Abs(filepath.Dir(file), to)
	}
	return file
}

var storePath = regexp.MustCompile(`/nix/store/[a-z0-9]{32}-([^/]+)/`)

// storePackage is the package name of a file in the Nix store, or "".
func storePackage(file string) string {
	if m := storePath.FindStringSubmatch(filepath.ToSlash(
		file)); m != nil {
		return m[1]
	}
	return ""
}
