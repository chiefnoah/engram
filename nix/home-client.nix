defaultPackage:
{
  config,
  lib,
  ...
}:
{
  imports = [ (import ./client-common.nix defaultPackage) ];

  config = lib.mkIf config.programs.engram.enable {
    home.packages = [ config.programs.engram.finalPackage ];
  };
}
