defaultPackage:
{
  config,
  lib,
  ...
}:
{
  imports = [ (import ./client-common.nix defaultPackage) ];

  config = lib.mkIf config.programs.engram.enable {
    environment.systemPackages = [ config.programs.engram.finalPackage ];
  };
}
