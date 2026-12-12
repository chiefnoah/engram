defaultPackage:
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.services.engram;

  listenPort = lib.toInt (lib.last (lib.splitString ":" cfg.listenAddress));

  isSecretPath = p: lib.hasPrefix "/" p && !(lib.hasPrefix "/nix/store/" p);

  execArgs =
    [
      "${cfg.package}/bin/engramd"
      "--listen"
      cfg.listenAddress
      "--db"
      cfg.dbPath
      "--max-import-bytes"
      (toString cfg.maxImportBytes)
    ]
    ++ lib.optionals (cfg.tokensFile != null) [
      "--tokens-file"
      "%d/tokens"
    ]
    ++ lib.optionals (cfg.tls.certFile != null) [
      "--tls-cert"
      "%d/tls-cert"
      "--tls-key"
      "%d/tls-key"
    ]
    ++ cfg.extraArgs;
in
{
  options.services.engram = {
    enable = lib.mkEnableOption "engram centralized memory server";

    package = lib.mkOption {
      type = lib.types.package;
      default = defaultPackage pkgs;
      description = "Package that provides the engramd binary.";
    };

    listenAddress = lib.mkOption {
      type = lib.types.str;
      default = "127.0.0.1:8420";
      description = "Address and port where engramd listens.";
    };

    dbPath = lib.mkOption {
      type = lib.types.str;
      default = "/var/lib/engram/engram.db";
      description = "Path to the SQLite database file.";
    };

    tokensFile = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      description = "Path outside /nix/store to a token rules file loaded through systemd LoadCredential.";
    };

    environmentFile = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      description = "Optional systemd EnvironmentFile outside /nix/store for secret variables.";
    };

    tls = {
      certFile = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        description = "Optional TLS certificate PEM path for direct HTTPS without an edge proxy.";
      };

      keyFile = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        description = "Optional TLS private key PEM path for direct HTTPS without an edge proxy.";
      };
    };

    maxImportBytes = lib.mkOption {
      type = lib.types.int;
      default = 16777216;
      description = "Maximum request size in bytes for /v1/import.";
    };

    openFirewall = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Open the configured TCP port in the NixOS firewall.";
    };

    extraArgs = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      description = "Additional command-line arguments passed to engramd.";
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = (cfg.tokensFile != null) || (cfg.environmentFile != null);
        message = "services.engram requires tokensFile or environmentFile.";
      }
      {
        assertion = cfg.tokensFile == null || isSecretPath cfg.tokensFile;
        message = "services.engram.tokensFile must be an absolute path outside /nix/store.";
      }
      {
        assertion = cfg.environmentFile == null || isSecretPath cfg.environmentFile;
        message = "services.engram.environmentFile must be an absolute path outside /nix/store.";
      }
      {
        assertion = (cfg.tls.certFile == null) == (cfg.tls.keyFile == null);
        message = "services.engram.tls requires both certFile and keyFile.";
      }
      {
        assertion = cfg.tls.keyFile == null || isSecretPath cfg.tls.keyFile;
        message = "services.engram.tls.keyFile must be an absolute path outside /nix/store.";
      }
    ];

    networking.firewall.allowedTCPPorts = lib.mkIf cfg.openFirewall [ listenPort ];

    systemd.services.engram = {
      description = "engram centralized agent memory server";
      after = [ "network-online.target" ];
      wants = [ "network-online.target" ];
      wantedBy = [ "multi-user.target" ];

      serviceConfig = {
        Type = "simple";
        DynamicUser = true;
        StateDirectory = "engram";
        StateDirectoryMode = "0750";
        ReadWritePaths = lib.optional (!(lib.hasPrefix "/var/lib/engram/" cfg.dbPath)) (dirOf cfg.dbPath);
        UMask = "0027";
        Restart = "on-failure";
        RestartSec = "5s";

        ExecStart = lib.escapeShellArgs execArgs;
        EnvironmentFile = lib.optional (cfg.environmentFile != null) cfg.environmentFile;
        LoadCredential =
          lib.optional (cfg.tokensFile != null) "tokens:${cfg.tokensFile}"
          ++ lib.optional (cfg.tls.certFile != null) "tls-cert:${cfg.tls.certFile}"
          ++ lib.optional (cfg.tls.keyFile != null) "tls-key:${cfg.tls.keyFile}";

        NoNewPrivileges = true;
        PrivateTmp = true;
        PrivateDevices = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        ProtectKernelTunables = true;
        ProtectKernelModules = true;
        ProtectControlGroups = true;
        RestrictNamespaces = true;
        RestrictRealtime = true;
        RestrictSUIDSGID = true;
        LockPersonality = true;
        MemoryDenyWriteExecute = true;
        CapabilityBoundingSet = "";
        RestrictAddressFamilies = [
          "AF_INET"
          "AF_INET6"
          "AF_UNIX"
        ];
        SystemCallFilter = [
          "@system-service"
          "~@privileged"
          "~@resources"
        ];
      };
    };
  };
}
