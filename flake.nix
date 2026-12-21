{
  description = "Development environment for the judge API, web, and infrastructure";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs =
    { nixpkgs, ... }:
    let
      systems = [
        "aarch64-darwin"
        "aarch64-linux"
        "x86_64-darwin"
        "x86_64-linux"
      ];
      forAllSystems = nixpkgs.lib.genAttrs systems;
    in
    {
      devShells = forAllSystems (
        system:
        let
          pkgs = import nixpkgs {
            inherit system;
            config.allowUnfreePredicate = pkg: nixpkgs.lib.getName pkg == "terraform";
          };
          # The frontend runs on Bun in development, CI, and Lambda. Keep this version equal to
          # web/package.json's packageManager and web/scripts/bun_release.py, which checks it.
          bun = pkgs.bun.overrideAttrs (
            finalAttrs: previousAttrs: {
              version = "1.5.0";
              src = finalAttrs.passthru.sources.${system};
              passthru = previousAttrs.passthru // {
                sources =
                  builtins.mapAttrs
                    (
                      _: source:
                      pkgs.fetchurl {
                        url = "https://github.com/oven-sh/bun/releases/download/bun-v${finalAttrs.version}/${source.asset}";
                        inherit (source) hash;
                      }
                    )
                    {
                      aarch64-darwin = {
                        asset = "bun-darwin-aarch64.zip";
                        hash = "sha256-8ZTCyXwYzzseVbW+hrzG8x2PthThltomaYbfRAJ+bmc=";
                      };
                      aarch64-linux = {
                        asset = "bun-linux-aarch64.zip";
                        hash = "sha256-JPAjC8twdHz0iSAZeiK6TgV9Z2NjgaOnZLanf3Bi8Vk=";
                      };
                      x86_64-linux = {
                        asset = "bun-linux-x64-baseline.zip";
                        hash = "sha256-leV+7L4V1FcLA1O60Onu4zZWyKTlM67oZ3ga2+LacB0=";
                      };
                    };
              };
            }
          );
        in
        {
          default = pkgs.mkShell {
            packages = with pkgs; [
              go
              python3
              gofumpt
              golangci-lint
              gopls
              bun
              postgresql_17
              gnumake
              awscli2
              terraform
              zip
            ];

            # Follow go.mod's toolchain line so local builds match CI, even before
            # nixpkgs packages that patch release. Go verifies it with the checksum database.
            GOTOOLCHAIN = "auto";
          };
        }
      );

      formatter = forAllSystems (
        system:
        let
          pkgs = import nixpkgs { inherit system; };
        in
        pkgs.nixfmt
      );
    };
}
