{
  description = "Tailscale exit node with per-device NordVPN routing";
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs =
    { nixpkgs, ... }:
    let
      inherit (nixpkgs) lib;
      release = builtins.fromJSON (builtins.readFile ./release.json);
      inherit (release) version;
      archives = {
        aarch64-darwin = "macos.zip";
        aarch64-linux = "linux-arm64.tar.gz";
        x86_64-linux = "linux-amd64.tar.gz";
      };
    in
    {
      packages = lib.mapAttrs (
        system: archive:
        let
          pkgs = nixpkgs.legacyPackages.${system};
          nord-exit = pkgs.stdenvNoCC.mkDerivation {
            pname = "nord-exit";
            inherit version;
            src = pkgs.fetchurl {
              url = "https://github.com/richard-better/nord-exit/releases/download/v${version}/nord-exit-${version}-${archive}";
              hash = release.hashes.${archive};
            };
            nativeBuildInputs = lib.optional pkgs.stdenv.hostPlatform.isDarwin pkgs.unzip;
            sourceRoot = ".";
            # Keep the Developer ID signature intact.
            dontFixup = true;
            installPhase = ''
              mkdir -p "$out/bin"
              install -m755 nord-exit "$out/bin/nord-exit"
            '';
            doInstallCheck = true;
            installCheckPhase = ''
              test "$("$out/bin/nord-exit" --version)" = "nord-exit ${version}"
            '';
            meta = {
              license = lib.licenses.mit;
              mainProgram = "nord-exit";
              homepage = "https://github.com/richard-better/nord-exit";
              platforms = builtins.attrNames archives;
            };
          };
        in
        {
          inherit nord-exit;
          default = nord-exit;
        }
      ) archives;
    };
}
