{
  description = "engram: centralized SQLite-backed memory service for AI agents";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    git-hooks = {
      url = "github:cachix/git-hooks.nix";
      inputs.nixpkgs.follows = "nixpkgs";
    };
    ngp-nur = {
      url = "github:chiefnoah/ngp-nur";
      inputs.nixpkgs.follows = "nixpkgs";
      inputs.pre-commit-hooks.follows = "git-hooks";
    };
  };

  outputs =
    {
      self,
      nixpkgs,
      git-hooks,
      ngp-nur,
    }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];

      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f (import nixpkgs { inherit system; }));

      vendorHash = "sha256-h49chNxOMzKUKN26Hf51eZjtfu7zIY0PRhI5w8XhDrQ=";

      mkPkg =
        pkgs:
        {
          pname,
          subPackages,
        }:
        pkgs.buildGoModule {
          inherit pname subPackages vendorHash;
          version = "0.1.0";
          src = self;
          env.CGO_ENABLED = 0;
          ldflags = [
            "-s"
            "-w"
            "-X main.version=0.1.0"
          ];
        };

      clientPkg = pkgs: self.packages.${pkgs.stdenv.hostPlatform.system}.engram;
      serverPkg = pkgs: self.packages.${pkgs.stdenv.hostPlatform.system}.engramd;
    in
    {
      packages = forAllSystems (pkgs: {
        engram = mkPkg pkgs {
          pname = "engram";
          subPackages = [ "cmd/engram" ];
        };

        engramd = mkPkg pkgs {
          pname = "engramd";
          subPackages = [ "cmd/engramd" ];
        };

        default = mkPkg pkgs {
          pname = "engram";
          subPackages = [
            "cmd/engram"
            "cmd/engramd"
          ];
        };
      });

      devShells = forAllSystems (
        pkgs:
        let
          preCommit = self.checks.${pkgs.stdenv.hostPlatform.system}.pre-commit-check;
        in
        {
          default = pkgs.mkShell {
            inherit (preCommit) shellHook;
            packages = [
              pkgs.go
              pkgs.sqlite
            ]
            ++ preCommit.enabledPackages;
          };
        }
      );

      nixosModules = {
        server = import ./nix/nixos-server.nix serverPkg;
        client = import ./nix/nixos-client.nix clientPkg;
        default = {
          imports = [
            self.nixosModules.server
            self.nixosModules.client
          ];
        };
      };

      homeManagerModules = {
        client = import ./nix/home-client.nix clientPkg;
        default = self.homeManagerModules.client;
      };

      checks = forAllSystems (
        pkgs:
        let
          inherit (nixpkgs) lib;

          hmEval = lib.evalModules {
            specialArgs = { inherit pkgs; };
            modules = [
              (
                { lib, ... }:
                {
                  options.home.packages = lib.mkOption {
                    type = lib.types.listOf lib.types.package;
                    default = [ ];
                  };
                  options.assertions = lib.mkOption {
                    type = lib.types.listOf lib.types.attrs;
                    default = [ ];
                  };
                }
              )
              self.homeManagerModules.default
              {
                programs.engram = {
                  enable = true;
                  url = "https://engram.example.com";
                  namespace = "/personal/main";
                  tokenFile = "/run/secrets/engram-token";
                };
              }
            ];
          };

          hmCheck =
            let
              failed = builtins.filter (a: !a.assertion) hmEval.config.assertions;
              wrapped = hmEval.config.programs.engram.finalPackage;
            in
            assert failed == [ ];
            pkgs.runCommand "check-engram-home-manager" { } ''
              PATH="${wrapped}/bin:$PATH" engram --help | grep -q "^  engram init"
              err1=$(PATH="${wrapped}/bin:$PATH" engram wake 2>&1 || true)
              echo "$err1" | grep -q "/run/secrets/engram-token"
              err2=$(ENGRAM_TOKEN_FILE=/tmp/override-tok PATH="${wrapped}/bin:$PATH" engram wake 2>&1 || true)
              echo "$err2" | grep -q "/tmp/override-tok"
              touch "$out"
            '';

          nixosChecks = lib.optionalAttrs pkgs.stdenv.hostPlatform.isLinux {
            nixos-modules =
              let
                sys = lib.nixosSystem {
                  system = pkgs.stdenv.hostPlatform.system;
                  modules = [
                    self.nixosModules.default
                    {
                      system.stateVersion = "25.05";
                      fileSystems."/" = {
                        device = "nodev";
                        fsType = "ext4";
                      };
                      boot.loader.grub.enable = false;
                      services.engram = {
                        enable = true;
                        tokensFile = "/run/secrets/engram-tokens";
                      };
                      programs.engram = {
                        enable = true;
                        url = "https://engram.example.com";
                        namespace = "/system/agent";
                        tokenFile = "/run/secrets/engram-token";
                      };
                    }
                  ];
                };
                failed = builtins.filter (a: !a.assertion) sys.config.assertions;
                svc = sys.config.systemd.services.engram.serviceConfig;
                wrapped = sys.config.programs.engram.finalPackage;
              in
              assert failed == [ ];
              assert lib.hasInfix "--tokens-file %d/tokens" svc.ExecStart;
              pkgs.runCommand "check-engram-nixos-modules" { } ''
                PATH="${wrapped}/bin:$PATH" engram --help | grep -q "^  engram init"
                "${serverPkg pkgs}/bin/engramd" --version | grep -q "engramd 0.1.0"
                touch "$out"
              '';
          };
        in
        {
          default = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
          engram = self.packages.${pkgs.stdenv.hostPlatform.system}.engram;
          engramd = self.packages.${pkgs.stdenv.hostPlatform.system}.engramd;
          home-manager-module = hmCheck;
          pre-commit-check = git-hooks.lib.${pkgs.stdenv.hostPlatform.system}.run {
            src = ./.;
            imports = [ ngp-nur.lib.gitHooksModules.noalloc ];
            hooks = {
              deadnix.enable = true;
              gofmt.enable = true;
              nixfmt.enable = true;
              statix.enable = true;
              noalloc = {
                enable = true;
                settings = {
                  goPackage = pkgs.go;
                  packages = [
                    "./cmd/engram"
                    "./internal/cli"
                    "./internal/client"
                    "./internal/core"
                    "./internal/protocol"
                    "./internal/server"
                  ];
                };
              };
            };
          };
        }
        // nixosChecks
      );
    };
}
