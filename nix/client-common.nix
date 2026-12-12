defaultPackage:
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.programs.engram;

  wrapArgs =
    lib.optionals (cfg.url != null) [
      "--set-default"
      "ENGRAM_URL"
      cfg.url
    ]
    ++ lib.optionals (cfg.namespace != null) [
      "--set-default"
      "ENGRAM_NAMESPACE"
      cfg.namespace
    ]
    ++ lib.optionals (cfg.tokenFile != null) [
      "--set-default"
      "ENGRAM_TOKEN_FILE"
      cfg.tokenFile
    ]
    ++ lib.optionals cfg.allowInsecure [
      "--set-default"
      "ENGRAM_ALLOW_INSECURE"
      "1"
    ];

  wrappedPackage =
    if wrapArgs == [ ] then
      cfg.package
    else
      pkgs.runCommand "engram-wrapped"
        {
          nativeBuildInputs = [ pkgs.makeBinaryWrapper ];
        }
        ''
          mkdir -p "$out/bin"
          makeBinaryWrapper \
            ${lib.escapeShellArg "${cfg.package}/bin/engram"} \
            "$out/bin/engram" \
            --inherit-argv0 \
            ${lib.escapeShellArgs wrapArgs}
        '';

  isSecretPath = p: lib.hasPrefix "/" p && !(lib.hasPrefix "/nix/store/" p);

  isNamespacePath =
    ns:
    builtins.match "^(/[A-Za-z0-9._-]+)+$" ns != null
    && builtins.all (seg: seg != "." && seg != "..") (lib.tail (lib.splitString "/" ns));
in
{
  options.programs.engram = {
    enable = lib.mkEnableOption "engram memory CLI client";

    package = lib.mkOption {
      type = lib.types.package;
      default = defaultPackage pkgs;
      description = "Package that provides the engram binary.";
    };

    url = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      description = "Default ENGRAM_URL for the wrapped engram binary.";
    };

    namespace = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      description = "Default ENGRAM_NAMESPACE path such as /personal/main.";
    };

    tokenFile = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      description = "Default ENGRAM_TOKEN_FILE path outside /nix/store.";
    };

    allowInsecure = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Allow plain HTTP to non-loopback servers by default.";
    };

    finalPackage = lib.mkOption {
      type = lib.types.package;
      readOnly = true;
      default = wrappedPackage;
      description = "Wrapped engram package installed by this module.";
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = cfg.tokenFile == null || isSecretPath cfg.tokenFile;
        message = "programs.engram.tokenFile must be an absolute path outside /nix/store.";
      }
      {
        assertion = cfg.namespace == null || isNamespacePath cfg.namespace;
        message = "programs.engram.namespace must be a canonical path such as /personal/main.";
      }
    ];
  };
}
