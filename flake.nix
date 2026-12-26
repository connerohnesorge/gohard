{
  description = "Go development shell";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    # The open FPGA tools of `.#fpga` only. Pinned apart from nixpkgs,
    # because the recordings in testdata/fpga name the versions they were
    # made with (internal/impl, Pinned): moving this pin means recording
    # again. Nothing else fetches it.
    nixpkgs-fpga.url = "https://releases.nixos.org/nixos/unstable/nixos-27.05pre1143916.23bf3288d87f/nixexprs.tar.xz";
    flake-utils.url = "github:numtide/flake-utils";
  };

  outputs = {
    self,
    nixpkgs,
    nixpkgs-fpga,
    flake-utils,
    ...
  }:
    flake-utils.lib.eachDefaultSystem (system: let
      pkgs = nixpkgs.legacyPackages.${system};
      version = "3.0.0";
      # The source copy has no .git, so the Go build info has no
      # vcs.revision: pass the flake's commit (#39). A dirty tree has
      # only dirtyRev ("<sha>-dirty"); with neither, gohard says unknown.
      commit = self.rev or self.dirtyRev or "";
      gohard = (pkgs.buildGoModule.override {go = pkgs.go_1_27;}) {
        pname = "gohard";
        inherit version;
        # Only the module sources; testdata submodules are not needed.
        src = pkgs.lib.cleanSource ./.;
        subPackages = ["cmd/gohard"];
        vendorHash = "sha256-xmx6COnpMZapnb+73e7LBg4rf7VrDv+Pf3okwfUk5AQ=";
        env.CGO_ENABLED = "0";
        ldflags = [
          "-s"
          "-w"
          "-X github.com/connerohnesorge/gohard/v3/internal/cli.Version=${version}"
          "-X github.com/connerohnesorge/gohard/v3/internal/cli.Commit=${commit}"
        ];
        doCheck = false;
        meta = {
          description = "VHDL language server with a built-in simulator";
          homepage = "https://github.com/connerohnesorge/gohard";
          mainProgram = "gohard";
        };
      };
      # Fonts for the README screenshots (docs/demo). makeFontsConf
      # points fontconfig at JetBrains Mono, which the vhs tape names.
      demoFonts = pkgs.makeFontsConf {
        fontDirectories = [ pkgs.jetbrains-mono ];
      };
      demoScreenshots = pkgs.writeShellScript "gohard-demo-screenshots" ''
        set -eu
        # render.sh checks for ttyd and ffmpeg itself. vhs uses them
        # but does not put their binaries on PATH.
        export PATH="${pkgs.lib.makeBinPath [
          pkgs.bash
          pkgs.coreutils
          pkgs.git
          pkgs.neovim
          pkgs.vhs
          pkgs.ttyd
          pkgs.ffmpeg
          pkgs.python3
        ]}:$PATH"
        export FONTCONFIG_FILE="${demoFonts}"
        export GOHARD_BIN="${gohard}/bin/gohard"
        dir=$PWD
        while [ "$dir" != / ] && [ ! -x "$dir/docs/demo/render.sh" ]; do
          dir=$(dirname "$dir")
        done
        cd "$dir"
        exec ./docs/demo/render.sh
      '';
    in {
      packages.default = gohard;
      packages.gohard = gohard;
      apps.default = {
        type = "app";
        program = "${gohard}/bin/gohard";
      };
      # Regenerates docs/images from the current gohard build.
      # From a checkout: nix run .#demo-screenshots
      apps.demo-screenshots = {
        type = "app";
        program = "${demoScreenshots}";
      };
      devShells.default = pkgs.mkShell {
        packages = with pkgs; [
          go_1_27
          gopls
          gotools
          golangci-lint
          delve
          gofumpt
          golines
          ghdl
          nvc
          lcov
          neovim
          helix
          # The VS Code extension (#3): npm, tsc, vsce and its tests.
          nodejs
        ] ++ lib.optionals stdenv.hostPlatform.isLinux [
          # Its end-to-end test runs VS Code on a virtual X display.
          xvfb-run
        ];

        shellHook = ''
          export GOPATH="''${XDG_CACHE_HOME:-$HOME/.cache}/gohard-go"
          export PATH="$GOPATH/bin:$PATH"
          # Run each go command in its own memory-capped systemd scope so a
          # runaway test is OOM-killed alone, not the whole terminal.
          # Set GOHARD_MEMCAP=0 to disable, or to another size (e.g. 8G).
          # The cap is per command, so go commands from every shell on the
          # machine also take one lock and run one at a time; a go command
          # started by a locked one (go generate, tests running go) skips
          # it. Set GOHARD_GOLOCK=0 to run without the lock.
          if [ "''${GOHARD_MEMCAP:-5G}" != 0 ] &&
            command -v systemd-run >/dev/null &&
            systemd-run --user --scope --quiet true 2>/dev/null; then
            capbin="''${XDG_CACHE_HOME:-$HOME/.cache}/gohard-bin"
            mkdir -p "$capbin"
            realgo="$(command -v go)"
            flockbin="$(command -v flock || true)"
            run="systemd-run --user --scope --quiet -p MemoryMax=''${GOHARD_MEMCAP:-5G} -p MemorySwapMax=0 $realgo"
            {
              echo '#!/bin/sh'
              if [ -n "$flockbin" ]; then
                cat <<EOF
          if [ "\''${GOHARD_GOLOCK:-1}" != 0 ] && [ -z "\''${GOHARD_GOLOCK_HELD:-}" ]; then
            GOHARD_GOLOCK_HELD=1
            export GOHARD_GOLOCK_HELD
            exec $flockbin "\''${XDG_RUNTIME_DIR:-/tmp}/gohard-golock" $run "\$@"
          fi
          EOF
              fi
              echo "exec $run \"\$@\""
            } > "$capbin/go.$$"
            chmod +x "$capbin/go.$$"
            # Rename, so a shell starting now never runs a half-written file.
            mv -f "$capbin/go.$$" "$capbin/go"
            export PATH="$capbin:$PATH"
          fi
          echo "Go $(go version | awk '{print $3}') devshell"
        '';
      };
      # The tools of `gohard impl` and of the developer oracles (#84, #88).
      # CI, `go test` and the other gohard commands never need them.
      devShells.fpga = let
        fpga = nixpkgs-fpga.legacyPackages.${system};
      in
        fpga.mkShell {
          packages = with fpga; [
            go_1_27
            ghdl
            nvc
            (yosys.withPlugins [yosys-ghdl])
            nextpnr
            icestorm
            trellis
            python3Packages.apycula
            iverilog
            sby
            abc-verifier
            yices
            z3
            bitwuzla
            aiger
            btor2tools
          ];
        };
    });
}
