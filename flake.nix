{
  description = "engram: centralized SQLite-backed memory service for AI agents";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  };

  outputs =
    { self, nixpkgs }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];

      forAllSystems =
        f:
        nixpkgs.lib.genAttrs systems (
          system:
          f (import nixpkgs { inherit system; })
        );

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

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = [
            pkgs.go
            pkgs.sqlite
          ];
        };
      });

      checks = forAllSystems (pkgs: {
        default = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
        engram = self.packages.${pkgs.stdenv.hostPlatform.system}.engram;
        engramd = self.packages.${pkgs.stdenv.hostPlatform.system}.engramd;
      });

      nixosModules = {
        engram = import ./nix/module.nix (
          pkgs: self.packages.${pkgs.stdenv.hostPlatform.system}.engramd
        );
        default = self.nixosModules.engram;
      };
    };
}
