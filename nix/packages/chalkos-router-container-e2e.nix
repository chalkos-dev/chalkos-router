# The container test, test/container, as one program, which the app container-test runs: it builds
# from chalkos-router's source and vendored modules.
{ chalkos-router }:
chalkos-router.overrideAttrs {
  pname = "chalkos-router-container-e2e";
  buildPhase = ''
    runHook preBuild
    go test -c -o chalkos-router-container-e2e ./test/container
    runHook postBuild
  '';
  installPhase = ''
    runHook preInstall
    install -Dm755 chalkos-router-container-e2e $out/bin/chalkos-router-container-e2e
    runHook postInstall
  '';
  meta.mainProgram = "chalkos-router-container-e2e";
}
