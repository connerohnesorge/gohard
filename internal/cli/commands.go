package cli

import "strings"

// Command is one gohard subcommand.
type Command struct {
	Name    string
	Args    string // positional synopsis for help, e.g. "[PATH...]"
	Summary string // one line for the command list
	// Subs, when set, are the allowed values of the first positional
	// argument, which is then required.
	Subs  []string
	Flags []Flag
	// Run executes the command. A nil Run means the command is not built
	// yet: the dispatcher reports cli/not-implemented and exits 2.
	Run func(inv *Invocation) Result
}

// formatFlag selects the diagnostic output format (#20).
var formatFlag = Flag{
	Name: "format", Kind: String, Value: "FORMAT", Default: "text",
	Enum:  []string{"text", "json", "sarif"},
	Usage: "diagnostic output format: text, json or sarif",
}

// checkFormatFlag is formatFlag plus JUnit XML, which only check
// writes (#61).
var checkFormatFlag = Flag{
	Name: "format", Kind: String, Value: "FORMAT", Default: "text",
	Enum:  []string{"text", "json", "sarif", "junit"},
	Usage: "diagnostic output format: text, json, sarif or junit",
}

var strictFlag = Flag{
	Name: "strict", Kind: Bool,
	Usage: "exit 1 on any warning (hints never fail a run)",
}

var defineFlag = Flag{
	Name: "define", Kind: Strings, Value: "NAME=VALUE",
	Usage: "define a conditional-analysis identifier " +
		"(overrides defines:)",
}

var seedFlag = Flag{
	Name: "seed", Kind: String, Value: "N|random",
	Usage: "simulation seed; 0 keeps declaration order",
}

// envFlag and realEnvFlag set the std.env environment of a simulation
// (#18).
var envFlag = Flag{
	Name: "env", Kind: Strings, Value: "NAME=VALUE",
	Usage: "set a variable GETENV sees in simulation " +
		"(overrides simulation.env.vars)",
}

var realEnvFlag = Flag{
	Name: "real-env", Kind: Bool,
	Usage: "let simulation read the real clock and environment; " +
		"the run is marked non-reproducible",
}

// topFlag and genericFlag choose the design to synthesize (#75). With
// check --replay, genericFlag is for the replayed entity (#100).
var topFlag = Flag{
	Name: "top", Kind: String, Value: "NAME",
	Usage: "the entity or configuration to synthesize",
}

var genericFlag = Flag{
	Name: "generic", Kind: Strings, Value: "NAME=VALUE",
	Usage: "set a generic of the --top unit",
}

var checkGenericFlag = Flag{
	Name: "generic", Kind: Strings, Value: "NAME=VALUE",
	Usage: "set a generic of the --top unit or, with --replay, of " +
		"the replayed entity",
}

var tbFlag = Flag{
	Name: "tb", Kind: String, Value: "NAME",
	Usage: "run only the testbench NAME",
}

// commands is every gohard command, sorted by name. Owning tickets fill
// in Run when they land (#20, #26, #28, #31, #32, #36, #1).
var commands = []Command{
	{
		Name: "check", Args: "[PATH...]",
		Summary: "parse and analyze VHDL; with --sim, run testbenches",
		Flags: []Flag{
			{
				Name: "allow-empty", Kind: Bool,
				Usage: "exit 0 when no VHDL files are found",
			},
			{
				Name: "coverage", Kind: Bool,
				Usage: "simulate and write statement, branch and " +
					"PSL cover coverage to .gohard/coverage (lcov)",
			},
			defineFlag,
			envFlag,
			checkFormatFlag,
			{
				Name: "formal", Kind: Bool,
				Usage: "also prove or refute the assertions and cover " +
					"directives of the --top unit; with --synth also " +
					"the findings of synthesis",
			},
			checkGenericFlag,
			realEnvFlag,
			replayFlags[0], replayFlags[1], replayFlags[2],
			replayFlags[3],
			{
				Name: "repro", Kind: String, Value: "FILE",
				Usage: "rerun the simulation recorded in a " +
					"repro file",
			},
			seedFlag,
			{
				Name: "sim", Kind: Bool,
				Usage: "also elaborate and simulate testbenches",
			},
			strictFlag,
			{
				Name: "synth", Kind: Bool,
				Usage: "also check that the design is synthesizable",
			},
			tbFlag,
			topFlag,
		},
	},
	{
		Name: "config", Args: "check|schema",
		Summary: "check gohard.yaml or print its JSON schema",
		Subs:    []string{"check", "schema"},
		Flags:   []Flag{defineFlag, formatFlag, strictFlag},
	},
	{
		Name: "coverage", Args: "merge FILE...",
		Summary: "sum lcov coverage files of several runs",
		Subs:    []string{"merge"},
		Flags: []Flag{
			{
				Name: "out", Short: "o", Kind: String,
				Value: "FILE",
				Usage: "write the merged file to FILE (a temp file, " +
					"then rename) instead of standard output",
			},
		},
	},
	{
		Name: "dap",
		Summary: "debug a testbench over the Debug Adapter " +
			"Protocol on stdio",
	},
	{
		Name: "fmt", Args: "[PATH... | -]",
		Summary: "format VHDL files in place (- for stdin to " +
			"stdout), or check formatting",
		Flags: []Flag{
			{
				Name: "allow-empty", Kind: Bool,
				Usage: "exit 0 when no VHDL files are found",
			},
			{
				Name: "check", Kind: Bool,
				Usage: "write nothing; exit 1 if a file would " +
					"change",
			},
			defineFlag,
			formatFlag,
			strictFlag,
		},
	},
	{
		Name: "formal", Args: "export|gen-tests [PATH...]",
		Summary: "write the model of a design's properties for other " +
			"tools, or a trace for each cover directive",
		Subs: []string{"export", "gen-tests"},
		Flags: []Flag{
			defineFlag,
			{
				Name: "format", Kind: String, Value: "FORMAT",
				Default: formalFormats[0].Name,
				Enum:    formalFormatNames(),
				Usage: "export: model format: " +
					strings.Join(formalFormatNames(), ", "),
			},
			genericFlag,
			{
				Name: "out", Short: "o", Kind: String, Value: "PATH",
				Usage: "export: write the model to the file PATH " +
					"instead of standard output; gen-tests: the " +
					"folder of the traces (needed)",
			},
			strictFlag,
			topFlag,
		},
	},
	{
		Name: "help", Args: "[COMMAND]",
		Summary: "show help for gohard or one command",
		// Run is set in init: runHelp reads this table.
	},
	{
		Name: "impl", Args: "[PATH...]",
		Summary: "build a bitstream with the open FPGA tools " +
			"(Yosys, nextpnr) and record the result",
		Flags: []Flag{
			{
				Name: "allow-unconstrained", Kind: Bool,
				Usage: "let nextpnr choose the pins of ports without " +
					"a constraint (iCE40, ECP5)",
			},
			{
				Name: "chip", Kind: String, Value: "NAME",
				Usage: "Gowin chip when the part number does not " +
					"tell, such as GW1N-9C",
			},
			{
				Name: "constraints", Kind: Strings, Value: "FILE",
				Usage: "a .pcf, .lpf or .cst pin file, or an .sdc " +
					"timing file, in place of the target's",
			},
			defineFlag,
			formatFlag,
			{
				Name: "freq", Kind: String, Value: "MHZ",
				Usage: "target frequency of clocks without a " +
					"constraint",
			},
			{
				Name: "frontend", Kind: String, Value: "NAME",
				Default: "auto",
				Enum: []string{"auto", "gohard", "ghdl",
					"ghdl-plugin"},
				Usage: "synthesize the VHDL with GoHard (iCE40 UP5K, " +
					"HX1K and HX8K), or with Yosys and ghdl or its GHDL " +
					"plugin; auto is gohard for the parts it can " +
					"build, else ghdl",
			},
			{
				Name: "generic", Kind: Strings, Value: "NAME=VALUE",
				Usage: "set a generic of the top-level entity",
			},
			{
				Name: "incremental", Kind: Bool,
				Usage: "keep the places and wires of the build " +
					"before where the netlist did not change",
			},
			{
				Name: "netlist", Kind: String, Value: "FILE",
				Usage: "build a netlist instead of the VHDL: RTLIL " +
					"(.il), or mapped Yosys JSON (.json)",
			},
			{
				Name: "part", Kind: String, Value: "NAME",
				Usage: "the device, such as ice40-up5k-sg48 " +
					"(default: the target's)",
			},
			{
				Name: "reports", Kind: Strings, Value: "FILE",
				Usage: "make the record from reports that Quartus " +
					"or Gowin EDA wrote, and run nothing",
			},
			{
				Name: "seed", Kind: Int, Value: "N", Default: "1",
				Usage: "place and route seed",
			},
			strictFlag,
			{
				Name: "target", Kind: String, Value: "NAME",
				Usage: "a target of gohard.yaml (default: the only " +
					"one), or with --part just the folder of the " +
					"results below .gohard/impl",
			},
			{
				Name: "timeout", Kind: String, Value: "DURATION",
				Default: "30m",
				Usage:   "stop a tool that runs longer than this",
			},
			{
				Name: "top", Kind: String, Value: "NAME",
				Usage: "the top-level entity (default: the target's, " +
					"or the only one)",
			},
		},
	},
	{
		Name: "import", Args: "FILE [CORE...]",
		Summary: "write gohard.yaml from a ModelSim, Vivado, Quartus, " +
			"FuseSoC or OSVVM project file",
		Flags: []Flag{
			{
				Name: "dir", Kind: String, Value: "DIR",
				Usage: "the folder vsim runs a .do script from " +
					"(default: the current folder)",
			},
			formatFlag,
		},
	},
	{
		Name: "libs", Args: "detect",
		Summary: "find vendor libraries and print gohard.yaml lines",
		Subs:    []string{"detect"},
		Flags: []Flag{
			{
				Name: "version", Kind: Strings,
				Value: "[TOOL=]VERSION",
				Usage: "pick the version of a tool installed more " +
					"than once (vivado, quartus, diamond, radiant, " +
					"libero, gowin)",
			},
			{
				Name: "write", Kind: Bool,
				Usage: "add the detected lines to gohard.yaml",
			},
		},
	},
	{
		Name: "lsp", Args: "[ACTION [ARG...]]",
		Summary: "run the language server, or one language-server " +
			"action",
		Flags: []Flag{
			{
				Name: "at", Kind: String, Value: "PATH:LINE:COL",
				Usage: "position of the action (1-based, UTF-8 " +
					"columns)",
			},
			defineFlag,
			{
				Name: "dry-run", Kind: Bool,
				Usage: "rename: print the edit plan, write nothing",
			},
			envFlag,
			{
				Name: "no-resource-operations", Kind: Bool,
				Usage: "codeaction: a client without the create " +
					"resource operation, which gets no action that " +
					"creates a file",
			},
			realEnvFlag,
			{
				Name: "record", Kind: String, Value: "DIR",
				Usage: "record every session to DIR/<n>.jsonl",
			},
			seedFlag,
			strictFlag,
			tbFlag,
		},
	},
	{
		Name: "parse", Args: "FILE",
		Summary: "report the syntax errors of a file; with --dump, " +
			"print its tree",
		Flags: []Flag{
			defineFlag,
			{
				Name: "dump", Kind: Bool,
				Usage: "print the concrete syntax tree in its stable " +
					"text form before the errors",
			},
		},
	},
	{
		Name: "synth", Args: "[PATH...]",
		Summary: "synthesize a design and write its netlist",
		Flags: []Flag{
			defineFlag,
			{
				Name: "device", Kind: String, Value: "DEVICE",
				Default: synthDeviceNames()[0],
				Enum:    synthDeviceNames(),
				Usage: "the part for --map: " +
					strings.Join(synthDeviceNames(), ", "),
			},
			{
				Name: "dsp", Kind: Bool,
				Usage: "map multiplications to DSP blocks (up5k)",
			},
			{
				Name: "dut", Kind: String, Value: "PATH",
				Usage: "for --format trace: the instance in the " +
					"simulation whose inputs drive the netlist " +
					"(default: the only one of the top)",
			},
			{
				Name: "format", Kind: String, Value: "FORMAT",
				Default: synthFormats[0].Name,
				Enum:    synthFormatNames(),
				Usage: "netlist format: " +
					strings.Join(synthFormatNames(), ", "),
			},
			genericFlag,
			{
				Name: "map", Kind: String, Value: "FAMILY",
				Enum: []string{"ice40"},
				Usage: "map the netlist to the primitives of a " +
					"family: ice40",
			},
			{
				Name: "out", Short: "o", Kind: String,
				Value: "FILE",
				Usage: "write the netlist to FILE (a temp file, " +
					"then rename) instead of standard output",
			},
			{
				Name: "stimulus", Kind: String, Value: "TRACE",
				Usage: "for --format trace: run the netlist with " +
					"the inputs of this simulation trace",
			},
			strictFlag,
			{
				Name: "tb", Kind: String, Value: "NAME",
				Usage: "for --format trace: simulate the testbench " +
					"NAME for the inputs",
			},
			topFlag,
		},
	},
	{
		Name: "trace", Args: "export TRACE | diff A B",
		Summary: "export a simulation trace to VCD, FST or GHW, or " +
			"compare two traces",
		Subs:  []string{"export", "diff"},
		Flags: traceFlags,
	},
	{
		Name: "version", Summary: "print the version, commit, IEEE " +
			"library and Go toolchain",
		Run: runVersion,
	},
}

func init() { lookup("help").Run = runHelp }

// lookup returns the command called name, or nil.
func lookup(name string) *Command {
	for i := range commands {
		if commands[i].Name == name {
			return &commands[i]
		}
	}
	return nil
}
